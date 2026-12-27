package tool

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// MaxPasswordBytes 是 bcrypt 可处理的密码最大字节数；超出会报错，需在入口拒绝。
const MaxPasswordBytes = 72

// dummyBcryptHash 用于邮箱不存在时执行一次等价耗时的 bcrypt 校验，
// 避免通过响应时间枚举已注册邮箱。
const dummyBcryptHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// PasswordTooLong 判断密码是否超过 bcrypt 的 72 字节上限。
func PasswordTooLong(password string) bool {
	return len([]byte(password)) > MaxPasswordBytes
}

// dummyEqualizePassword 用于超长输入时的等耗时对比：bcrypt 对超过 72 字节的密码
// 会直接返回错误而不执行哈希计算，因此必须换成固定合法长度输入才能消耗同等 CPU。
const dummyEqualizePassword = "dummy-password-for-timing-equalization"

// EqualizePasswordTiming 与一次真实 bcrypt 校验保持相近耗时，仅供登录失败路径调用。
func EqualizePasswordTiming(password string) {
	if PasswordTooLong(password) {
		password = dummyEqualizePassword
	}
	_ = bcrypt.CompareHashAndPassword([]byte(dummyBcryptHash), []byte(password))
}

// HashPassword 使用 bcrypt（随机盐）生成密码哈希。
func HashPassword(password string) (string, error) {
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hashed), nil
}

// VerifyPassword 校验明文密码与存储值是否匹配，并返回是否需要把存量
// 无盐 MD5 升级为 bcrypt。存量值仅在登录成功时透明升级，避免强制重置。
func VerifyPassword(stored, password string) (match bool, needsUpgrade bool, err error) {
	if isBcryptHash(stored) {
		// bcrypt 只使用前 72 字节；先拒绝超长输入，避免 72 字节密码被任意后缀匹配。
		if PasswordTooLong(password) {
			return false, false, nil
		}
		if err := bcrypt.CompareHashAndPassword([]byte(stored), []byte(password)); err != nil {
			// 错密码与损坏的哈希都按认证失败处理，避免把内部错误暴露成 500。
			return false, false, nil
		}
		return true, false, nil
	}

	// 历史数据：无盐 MD5 十六进制串。
	sum := md5.Sum([]byte(password))
	legacy := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(stored), []byte(legacy)) == 1 {
		return true, true, nil
	}
	return false, false, nil
}

func IsBcryptHash(stored string) bool {
	return isBcryptHash(stored)
}

func isBcryptHash(stored string) bool {
	return strings.HasPrefix(stored, "$2a$") ||
		strings.HasPrefix(stored, "$2b$") ||
		strings.HasPrefix(stored, "$2y$")
}
