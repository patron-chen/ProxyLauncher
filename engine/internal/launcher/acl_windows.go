//go:build windows

package launcher

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	seFileObject            = 1
	daclSecurityInformation = 0x00000004
	grantAccess             = 1
	trusteeIsSid            = 0
	trusteeIsWellKnownGroup = 5
	objectInheritAce        = 0x1
	containerInheritAce     = 0x2
	genericRead             = 0x80000000
	genericExecute          = 0x20000000
	fileGenericRead         = 0x00120089
	fileGenericExecute      = 0x001200A0
	aclSizeInformationClass = 2
	accessAllowedAceType    = 0
)

type trusteeW struct {
	MultipleTrustee          uintptr
	MultipleTrusteeOperation uint32
	TrusteeForm              uint32
	TrusteeType              uint32
	Name                     uintptr
}

type explicitAccessW struct {
	AccessPermissions uint32
	AccessMode        uint32
	Inheritance       uint32
	Trustee           trusteeW
}

type aclSizeInformation struct {
	AceCount      uint32
	AclBytesInUse uint32
	AclBytesFree  uint32
}

type aceHeader struct {
	AceType  byte
	AceFlags byte
	AceSize  uint16
}

type accessAllowedAce struct {
	Header   aceHeader
	Mask     uint32
	SidStart uint32
}

var (
	advapi32                    = syscall.NewLazyDLL("advapi32.dll")
	procConvertStringSidToSidW  = advapi32.NewProc("ConvertStringSidToSidW")
	procGetNamedSecurityInfoW   = advapi32.NewProc("GetNamedSecurityInfoW")
	procSetNamedSecurityInfoW   = advapi32.NewProc("SetNamedSecurityInfoW")
	procSetEntriesInAclW        = advapi32.NewProc("SetEntriesInAclW")
	procGetAclInformation       = advapi32.NewProc("GetAclInformation")
	procGetAce                  = advapi32.NewProc("GetAce")
	procEqualSid                = advapi32.NewProc("EqualSid")
	procLocalFree               = kernel32.NewProc("LocalFree")
)

// EnsureAppContainerAccess 幂等地为指定目录授予 ALL APPLICATION PACKAGES (S-1-15-2-1) 读取与执行权限，
// 解决 Chromium AppContainer 沙箱子进程及商店应用无法加载 Hook DLL 的问题。
func EnsureAppContainerAccess(folderPath string) error {
	if folderPath == "" {
		return nil
	}
	sidStr, err := syscall.UTF16PtrFromString("S-1-15-2-1")
	if err != nil {
		return err
	}
	var appPackageSid uintptr
	ok, _, _ := procConvertStringSidToSidW.Call(uintptr(unsafe.Pointer(sidStr)), uintptr(unsafe.Pointer(&appPackageSid)))
	if ok == 0 || appPackageSid == 0 {
		// 旧版系统不支持 AppContainer SID 时直接跳过
		return nil
	}
	defer procLocalFree.Call(appPackageSid)

	folderPtr, err := syscall.UTF16PtrFromString(folderPath)
	if err != nil {
		return err
	}
	var oldDacl uintptr
	var sd uintptr
	ret, _, _ := procGetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(folderPtr)),
		seFileObject,
		daclSecurityInformation,
		0,
		0,
		uintptr(unsafe.Pointer(&oldDacl)),
		0,
		uintptr(unsafe.Pointer(&sd)),
	)
	if ret != 0 {
		return fmt.Errorf("GetNamedSecurityInfoW(%s): %w", folderPath, syscall.Errno(ret))
	}
	if sd != 0 {
		defer procLocalFree.Call(sd)
	}

	if oldDacl != 0 && hasAppContainerReadExecute(oldDacl, appPackageSid) {
		return nil
	}

	ea := explicitAccessW{
		AccessPermissions: genericRead | genericExecute,
		AccessMode:        grantAccess,
		Inheritance:       containerInheritAce | objectInheritAce,
		Trustee: trusteeW{
			TrusteeForm: trusteeIsSid,
			TrusteeType: trusteeIsWellKnownGroup,
			Name:        appPackageSid,
		},
	}
	var newDacl uintptr
	ret, _, _ = procSetEntriesInAclW.Call(1, uintptr(unsafe.Pointer(&ea)), oldDacl, uintptr(unsafe.Pointer(&newDacl)))
	if ret != 0 {
		return fmt.Errorf("SetEntriesInAclW(%s): %w", folderPath, syscall.Errno(ret))
	}
	if newDacl != 0 {
		defer procLocalFree.Call(newDacl)
	}

	ret, _, _ = procSetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(folderPtr)),
		seFileObject,
		daclSecurityInformation,
		0,
		0,
		newDacl,
		0,
	)
	if ret != 0 {
		return fmt.Errorf("SetNamedSecurityInfoW(%s): %w", folderPath, syscall.Errno(ret))
	}
	return nil
}

func hasAppContainerReadExecute(dacl uintptr, sid uintptr) bool {
	var info aclSizeInformation
	ok, _, _ := procGetAclInformation.Call(dacl, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), aclSizeInformationClass)
	if ok == 0 {
		return false
	}
	const requiredMask = fileGenericRead | fileGenericExecute
	for i := uint32(0); i < info.AceCount; i++ {
		var acePtr unsafe.Pointer
		if ok, _, _ := procGetAce.Call(dacl, uintptr(i), uintptr(unsafe.Pointer(&acePtr))); ok == 0 || acePtr == nil {
			continue
		}
		header := (*aceHeader)(acePtr)
		if header.AceType != accessAllowedAceType {
			continue
		}
		ace := (*accessAllowedAce)(acePtr)
		aceSid := uintptr(unsafe.Pointer(&ace.SidStart))
		eq, _, _ := procEqualSid.Call(aceSid, sid)
		if eq != 0 && (ace.Mask&requiredMask) == requiredMask {
			return true
		}
	}
	return false
}
