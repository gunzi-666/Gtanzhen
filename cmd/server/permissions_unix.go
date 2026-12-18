//go:build unix

package main

import "syscall"

// 限制新建 SQLite 主库、WAL 和临时文件的默认权限。
func restrictFiles() { syscall.Umask(0077) }
