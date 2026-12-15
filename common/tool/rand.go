package tool

import (
	"crypto/rand"
	"io"
)

const letterBytes = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// RandStringBytes 使用 crypto/rand 生成安全随机字符串；拒绝采样避免取模偏差。
func RandStringBytes(n int) string {
	if n <= 0 {
		return ""
	}
	// 只接受完整覆盖字符集倍数范围的上限字节，其余丢弃重采样。
	const limit = 256 - (256 % len(letterBytes))
	b := make([]byte, n)
	buf := make([]byte, n*2)
	for i := 0; i < n; {
		if _, err := io.ReadFull(rand.Reader, buf); err != nil {
			panic("crypto/rand: " + err.Error())
		}
		for _, v := range buf {
			if int(v) >= limit {
				continue
			}
			b[i] = letterBytes[int(v)%len(letterBytes)]
			i++
			if i == n {
				break
			}
		}
	}
	return string(b)
}
