package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type probeReport struct {
	Role       string `json:"processRole"`
	Arch       string `json:"arch"`
	CigEnabled bool   `json:"cigEnabled"`
	Zone       string `json:"timezoneKey"`
	Winter     int    `json:"winterLocalHour"`
	Summer     int    `json:"summerLocalHour"`
	User       string `json:"userLocale"`
	System     string `json:"systemLocale"`
	Proxy      string `json:"proxy"`
	Strict     string `json:"strictChildInjection"`
}

type localeProbe struct {
	timezone string
	language string
	zone     string
	winter   int
	summer   int
}

var londonProbe = localeProbe{"Europe/London", "en-GB", "GMT Standard Time", 12, 13}

func (want localeProbe) matches(report probeReport) bool {
	return report.Zone == want.zone && report.Winter == want.winter && report.Summer == want.summer &&
		report.User == want.language && report.System == want.language
}

type probeSettings struct {
	Proxy    string `json:"proxy"`
	Timezone string `json:"timezone"`
	Language string `json:"language"`
	Strict   *bool  `json:"strictChildInjection,omitempty"`
}

func testEngine(engine, probe string) error {
	scratch, err := os.MkdirTemp(filepath.Dir(probe), "probe results ")
	if err != nil {
		return err
	}
	env := append(os.Environ(), "LOCALAPPDATA="+scratch, "HTTPS_PROXY=http://127.0.0.1:9999")
	baselinePath := filepath.Join(scratch, "baseline.json")
	if _, err := runProbeCommand(env, probe, "--result", baselinePath); err != nil {
		return err
	}
	baseline, err := readProbeReport(baselinePath)
	if err != nil {
		return err
	}
	pacific := localeProbe{"America/Los_Angeles", "en-US", "Pacific Standard Time", 4, 5}
	disabled := false
	for _, test := range []struct {
		name   string
		values probeSettings
		locale localeProbe
		strict string
	}{
		{"default", probeSettings{"socks5://127.0.0.1:1080", pacific.timezone, pacific.language, nil}, pacific, "1"},
		{"custom", probeSettings{"http://127.0.0.1:8888", londonProbe.timezone, londonProbe.language, &disabled}, londonProbe, "0"},
		{"off", probeSettings{}, localeProbe{"", "", baseline.Zone, baseline.Winter, baseline.Summer}, "1"},
	} {
		result := filepath.Join(scratch, test.name+".json")
		report, err := launchEngineProbe(engine, probe, result, env, test.values)
		if err != nil {
			return err
		}
		if report.Proxy != test.values.Proxy || report.Strict != test.strict {
			return fmt.Errorf("%s proxy or strict flag mismatch: %+v", test.name, report)
		}
		if test.name == "off" {
			if report.Zone != baseline.Zone || report.User != baseline.User || report.System != baseline.System {
				return fmt.Errorf("disabled settings did not restore the baseline: %+v", report)
			}
		} else if !test.locale.matches(report) {
			return fmt.Errorf("%s locale mismatch: %+v", test.name, report)
		}
	}
	fmt.Println("Launch probe passed: default, custom, and disabled settings.")
	return nil
}

func launchEngineProbe(engine, probe, result string, env []string, values probeSettings) (probeReport, error) {
	request := struct {
		Operation  string        `json:"operation"`
		Executable string        `json:"executable"`
		Values     probeSettings `json:"values"`
		Arguments  []string      `json:"arguments"`
	}{"launch", probe, values, []string{"--result", result}}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(request); err != nil {
		return probeReport{}, err
	}
	command := exec.Command(engine, "--gui-request")
	command.Env = env
	command.Stdin = &input
	output, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return probeReport{}, fmt.Errorf("GUI launch failed: %w: %s", err, exit.Stderr)
		}
		return probeReport{}, err
	}
	var reply struct{ Error string }
	if err := json.Unmarshal(output, &reply); err != nil {
		return probeReport{}, fmt.Errorf("invalid GUI launch response: %w", err)
	}
	if reply.Error != "" {
		return probeReport{}, errors.New(reply.Error)
	}
	// The GUI launch detaches before the probe writes its result.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		report, err := readProbeReport(result)
		if err == nil {
			return report, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return probeReport{}, fmt.Errorf("no complete probe report at %s", result)
}

func readProbeReport(path string) (probeReport, error) {
	var report probeReport
	data, err := os.ReadFile(path)
	if err != nil {
		return report, err
	}
	err = json.Unmarshal(data, &report)
	return report, err
}

func testNative(launcher, probe string) error {
	scratch, err := os.MkdirTemp(filepath.Dir(probe), "native-probe-")
	if err != nil {
		return err
	}
	env := append(os.Environ(), "LOCALAPPDATA="+scratch)
	cases := []localeProbe{
		{"America/New_York", "en-US", "Eastern Standard Time", 7, 8},
		{"Asia/Hong_Kong", "zh-HK", "China Standard Time", 20, 20},
		londonProbe,
	}
	for _, strict := range []bool{true, false} {
		config := filepath.Join(scratch, fmt.Sprintf("strict-%t.json", strict))
		content := fmt.Sprintf("{\"apps\":{\"probe\":{\"strictChildInjection\":%t}}}\r\n", strict)
		if err := os.WriteFile(config, []byte(content), 0o644); err != nil {
			return err
		}
		for _, probeCase := range cases {
			output, err := runProbeCommand(env, launcher, "--app", "probe", "--app-path", probe, "--config",
				config, "--wait", "--timezone", probeCase.timezone, "--language", probeCase.language)
			if err != nil {
				return err
			}
			if _, err := checkNativeReports(output, probeCase); err != nil {
				return fmt.Errorf("%s with strictChildInjection=%t: %w", probeCase.timezone, strict, err)
			}
			fmt.Printf("Passed parent + child: %s + %s, strictChildInjection=%t\n", probeCase.timezone, probeCase.language, strict)
		}
	}

	// 验证 CIG (BLOCK_NON_MICROSOFT_BINARIES) 受保护子进程延迟恢复
	cigOutput, err := runProbeCommand(env, launcher, "--app", "probe", "--app-path", probe,
		"--wait", "--timezone", londonProbe.timezone, "--language", londonProbe.language, "--", "--cig-child")
	if err != nil {
		return fmt.Errorf("CIG child probe failed: %w", err)
	}
	cigReports, err := checkNativeReports(cigOutput, londonProbe)
	if err != nil {
		return fmt.Errorf("CIG child probe report check failed: %w", err)
	}
	if !cigReports["child"].CigEnabled {
		return fmt.Errorf("expected CIG policy restored on child process, got cigEnabled=false")
	}
	fmt.Println("Passed CIG deferred mitigation policy child injection + restore verification.")

	// 验证 x64 -> x86 与 x86 -> x64 跨架构子进程注入链
	probeX86 := filepath.Join(filepath.Dir(probe), "spoof-probe-x86.exe")
	if _, statErr := os.Stat(probeX86); statErr == nil {
		crossOut64To32, err := runProbeCommand(env, launcher, "--app", "probe", "--app-path", probe,
			"--wait", "--timezone", londonProbe.timezone, "--language", londonProbe.language, "--", "--spawn", probeX86)
		if err != nil {
			return fmt.Errorf("x64->x86 cross-arch probe failed: %w", err)
		}
		reports64To32, err := checkNativeReports(crossOut64To32, londonProbe)
		if err != nil {
			return fmt.Errorf("x64->x86 report check failed: %w", err)
		}
		if reports64To32["parent"].Arch != "x64" || reports64To32["child"].Arch != "x86" {
			return fmt.Errorf("unexpected arch pair for x64->x86: parent=%s child=%s", reports64To32["parent"].Arch, reports64To32["child"].Arch)
		}
		fmt.Println("Passed x64 -> x86 cross-architecture child injection.")

		crossOut32To64, err := runProbeCommand(env, launcher, "--app", "probe", "--app-path", probeX86,
			"--wait", "--timezone", londonProbe.timezone, "--language", londonProbe.language, "--", "--spawn", probe)
		if err != nil {
			return fmt.Errorf("x86->x64 cross-arch probe failed: %w", err)
		}
		reports32To64, err := checkNativeReports(crossOut32To64, londonProbe)
		if err != nil {
			return fmt.Errorf("x86->x64 report check failed: %w", err)
		}
		if reports32To64["parent"].Arch != "x86" || reports32To64["child"].Arch != "x64" {
			return fmt.Errorf("unexpected arch pair for x86->x64: parent=%s child=%s", reports32To64["parent"].Arch, reports32To64["child"].Arch)
		}
		fmt.Println("Passed x86 -> x64 cross-architecture child injection.")
	}
	return nil
}

func checkNativeReports(output []byte, probeCase localeProbe) (map[string]probeReport, error) {
	decoder := json.NewDecoder(bytes.NewReader(output))
	roles := map[string]bool{"parent": false, "child": false}
	found := map[string]probeReport{}
	for {
		var report probeReport
		err := decoder.Decode(&report)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid native probe response: %w\n%s", err, output)
		}
		seen, known := roles[report.Role]
		if !known || seen || !probeCase.matches(report) {
			return nil, fmt.Errorf("unexpected report: %+v", report)
		}
		roles[report.Role] = true
		found[report.Role] = report
	}
	if !roles["parent"] || !roles["child"] {
		return nil, fmt.Errorf("expected one parent and one child report")
	}
	return found, nil
}

func runProbeCommand(env []string, path string, args ...string) ([]byte, error) {
	command := exec.Command(path, args...)
	command.Env = env
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s failed: %w\n%s", filepath.Base(path), err, output)
	}
	return output, nil
}
