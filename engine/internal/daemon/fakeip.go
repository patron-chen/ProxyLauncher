package daemon

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
)

const DefaultFakeIPCIDR = "198.18.0.0/16"

// FakeIPPool 为透明代理维护并发安全的 IPv4 占位地址 <-> 域名映射池。
type FakeIPPool struct {
	mu          sync.RWMutex
	network     uint32
	mask        uint32
	firstHost   uint32
	lastHost    uint32
	nextCursor  uint32
	hostToIP    map[string]uint32
	ipToHost    map[uint32]string
	allocOrder  []uint32
	maxEntries  int
}

// ParseFakeIPCIDR 解析并校验 FakeIP IPv4 网段（前缀长度 8..28，避开 0/8、127.0.0.1 及 >=224/4）。
func ParseFakeIPCIDR(cidr string) (uint32, uint32, error) {
	cidr = strings.TrimSpace(cidr)
	if cidr == "" {
		cidr = DefaultFakeIPCIDR
	}
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid FakeIP CIDR %q: %w", cidr, err)
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return 0, 0, fmt.Errorf("FakeIP CIDR must be IPv4: %q", cidr)
	}
	ones, bits := ipNet.Mask.Size()
	if bits != 32 || ones < 8 || ones > 28 {
		return 0, 0, fmt.Errorf("FakeIP prefix length must be between /8 and /28: %q", cidr)
	}
	netIP := ipNet.IP.To4()
	if netIP[0] == 0 || netIP[0] >= 224 {
		return 0, 0, fmt.Errorf("FakeIP CIDR cannot use reserved range: %q", cidr)
	}
	if netIP[0] == 127 && netIP[1] == 0 && netIP[2] == 0 {
		return 0, 0, fmt.Errorf("FakeIP CIDR cannot overlap 127.0.0.0/24: %q", cidr)
	}
	network := binary.BigEndian.Uint32(netIP)
	mask := binary.BigEndian.Uint32(ipNet.Mask)
	return network, mask, nil
}

func NewFakeIPPool(cidr string) (*FakeIPPool, error) {
	network, mask, err := ParseFakeIPCIDR(cidr)
	if err != nil {
		return nil, err
	}
	broadcast := network | ^mask
	firstHost := network + 10
	lastHost := broadcast - 1
	if firstHost >= lastHost {
		return nil, fmt.Errorf("FakeIP CIDR %q is too small", cidr)
	}
	capacity := int(lastHost - firstHost + 1)
	if capacity > 65500 {
		capacity = 65500
	}
	return &FakeIPPool{
		network:    network,
		mask:       mask,
		firstHost:  firstHost,
		lastHost:   lastHost,
		nextCursor: firstHost,
		hostToIP:   make(map[string]uint32),
		ipToHost:   make(map[uint32]string),
		maxEntries: capacity,
	}, nil
}

func (p *FakeIPPool) Network() uint32 { return p.network }
func (p *FakeIPPool) Mask() uint32    { return p.mask }

func (p *FakeIPPool) ContainsIPv4(ip uint32) bool {
	return (ip & p.mask) == p.network
}

// Allocate 为域名分配或复用已有的 FakeIPv4。
func (p *FakeIPPool) Allocate(host string) net.IP {
	normalized := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	p.mu.Lock()
	defer p.mu.Unlock()

	if existing, ok := p.hostToIP[normalized]; ok {
		return uint32ToIPv4(existing)
	}

	var chosen uint32
	if len(p.ipToHost) < p.maxEntries {
		for tries := 0; tries < p.maxEntries; tries++ {
			candidate := p.nextCursor
			p.nextCursor++
			if p.nextCursor > p.lastHost {
				p.nextCursor = p.firstHost
			}
			if _, used := p.ipToHost[candidate]; !used {
				chosen = candidate
				break
			}
		}
	}
	if chosen == 0 {
		// 池满时按 FIFO 淘汰最早条目
		oldest := p.allocOrder[0]
		p.allocOrder = p.allocOrder[1:]
		if oldHost, ok := p.ipToHost[oldest]; ok {
			delete(p.hostToIP, oldHost)
		}
		chosen = oldest
	}

	p.hostToIP[normalized] = chosen
	p.ipToHost[chosen] = normalized
	p.allocOrder = append(p.allocOrder, chosen)
	return uint32ToIPv4(chosen)
}

// Lookup 根据 FakeIPv4 反查域名。
func (p *FakeIPPool) Lookup(ip uint32) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	host, ok := p.ipToHost[ip]
	return host, ok
}

func uint32ToIPv4(value uint32) net.IP {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], value)
	return net.IPv4(b[0], b[1], b[2], b[3])
}
