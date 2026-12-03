// file.reveal（A4 文件卡跳编辑器）：工作区文件交给客户端壳打开的白名单判定。
//
// **信任边界**：路径净化后必须仍在该会话工作目录之内——share_file 的
// resolveSharePath 同一条判据（`..` 按元素拒绝 + 前缀比对），单独提出来是
// 因为 reveal 没有"读文件"动作，判定要能独立测试（路径白名单测试只打这个
// 纯函数）。后端只校验并返回绝对路径；打开动作由客户端壳执行——后端不碰
// GUI（无头服务/远程访问时壳侧本来就不在，渲染层无壳桥时动作不可见）。

package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func pathWithinBase(base, target string) bool {
	if runtime.GOOS == "windows" {
		b := strings.ToLower(base)
		t := strings.ToLower(target)
		return t == b || strings.HasPrefix(t, b+string(filepath.Separator))
	}
	return target == base || strings.HasPrefix(target, base+string(filepath.Separator))
}

func resolveWorkspacePath(base, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", os.ErrInvalid
	}
	absBase := base
	if absBase == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		absBase = wd
	}
	absBase, err := filepath.Abs(absBase)
	if err != nil {
		return "", err
	}
	var target string
	if filepath.IsAbs(path) {
		target = filepath.Clean(path)
	} else {
		target = filepath.Clean(filepath.Join(absBase, path))
	}
	for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", os.ErrInvalid
		}
	}
	if !pathWithinBase(absBase, target) {
		return "", os.ErrInvalid
	}
	// 若目标已存在，解析符号链接防止目录逃逸。
	if realTarget, err := filepath.EvalSymlinks(target); err == nil {
		realBase := absBase
		if rb, err := filepath.EvalSymlinks(absBase); err == nil {
			realBase = rb
		}
		if !pathWithinBase(realBase, realTarget) {
			return "", os.ErrInvalid
		}
	}
	return target, nil
}
