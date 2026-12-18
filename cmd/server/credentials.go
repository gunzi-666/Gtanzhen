package main

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strings"

	"probe/internal/server/store"
)

// 已有数据库密码时无需重新设置初始口令。只有明确没有配置时才能使用启动值。
func bootstrapPassword(st *store.Store, value, file string) (string, error) {
	stored, found, err := st.LookupSetting("admin_pass_hash")
	if err != nil {
		return "", errors.New("读取管理员凭据失败")
	}
	if found {
		if stored == "" {
			return "", errors.New("已存管理员凭据无效")
		}
		return "", nil
	}
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			return "", errors.New("无法打开管理员密码文件")
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return "", errors.New("请使用仅所有者可读的管理员密码文件（0600 或 0400）")
		}
		data, err := io.ReadAll(io.LimitReader(f, 4097))
		if err != nil || len(data) > 4096 {
			return "", errors.New("读取管理员密码文件失败")
		}
		value = strings.TrimRight(string(data), "\r\n")
	}
	if len(strings.TrimSpace(value)) < 12 {
		return "", errors.New("请通过 -pass-file 或 PROBE_PASS_FILE 设置至少 12 字节的初始密码")
	}
	return value, nil
}
