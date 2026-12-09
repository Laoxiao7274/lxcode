//go:build windows

package atomicfile

import "golang.org/x/sys/windows"

// replaceFile 在 Windows 上优先使用内核 MoveFileEx(REPLACE_EXISTING | WRITE_THROUGH)
// 一步原子替换目标文件，消除 os.Rename 失败走 .bak 备份的 ~16 次系统调用与非原子窗口。
func replaceFile(tmpName, path, dir string) error {
	from, err := windows.UTF16PtrFromString(tmpName)
	if err == nil {
		if to, err2 := windows.UTF16PtrFromString(path); err2 == nil {
			flags := uint32(windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH)
			if err3 := windows.MoveFileEx(from, to, flags); err3 == nil {
				return nil
			}
		}
	}
	return renameViaBackup(tmpName, path, dir)
}
