//go:build windows

package access

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func setProtectedOwnerDACL(path, aceFlags string) error {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sddl := "D:P(A;" + aceFlags + ";FA;;;" + user.User.Sid.String() + ")"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("构造安全描述符失败：%w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("读取 DACL 失败：%w", err)
	}
	const flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("设置 ACL 失败（%s）：%w", path, err)
	}
	return nil
}

// hardenFileACL 以原生 Win32 API 移除继承 ACL 并仅保留当前用户完全控制。
func hardenFileACL(path string) error {
	return setProtectedOwnerDACL(path, "")
}

// hardenDirACL 收紧目录及其新建子项的默认继承 DACL，避免私钥临时文件落盘前暴露给同机其他用户。
func hardenDirACL(path string) error {
	return setProtectedOwnerDACL(path, "OICI")
}
