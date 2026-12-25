// Package crypto 封裝憑證加密。格式必須與舊 Cloud Console（D1／WebCrypto）
// 完全相容：AES-256-GCM、12 bytes IV、標準 Base64、固定 AAD 前綴。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

// AAD 網域沿用舊版前綴；即使產品改名也不可變更，否則既有密文無法解密。
const (
	AWSAAD        = "aws-console-credentials:v1"
	OCIAAD        = "oci-console-credentials:v1"
	OIDCSecretAAD = "aws-console-oidc-secret:v1"
	// ProxyPasswordAAD 與舊版代理密碼密文相容。
	ProxyPasswordAAD = "aws-console-proxy-password:v1"
	// DDNSTokenAAD 與舊版 Cloudflare DDNS Token 密文相容。
	DDNSTokenAAD = "aws-console-ddns-token:v1"
	// CaptchaSecretAAD 與舊版人機驗證密鑰密文相容。
	CaptchaSecretAAD = "aws-console-captcha-secret:v1"
	// AliyunAAD 用於阿里雲 AccessKey Secret。
	AliyunAAD = "aliyun-guard-credentials:v1"
)

// DecodeKey 解析 Base64 主金鑰，必須剛好 32 bytes。
func DecodeKey(encoded string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("CREDENTIAL_ENCRYPTION_KEY 不是有效的 Base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("CREDENTIAL_ENCRYPTION_KEY 必須是 32 bytes")
	}
	return key, nil
}

// Encrypt 以 AES-256-GCM 加密明文，回傳 ciphertext 與 iv（皆標準 Base64）。
func Encrypt(key, plaintext []byte, aad string) (ciphertext, iv string, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", "", err
	}
	sealed := gcm.Seal(nil, nonce, plaintext, []byte(aad))
	return base64.StdEncoding.EncodeToString(sealed), base64.StdEncoding.EncodeToString(nonce), nil
}

// Decrypt 解密既有密文；aad 必須與加密時完全相同。
func Decrypt(key []byte, ciphertext, iv string, aad string) ([]byte, error) {
	sealed, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("ciphertext 不是有效的 Base64: %w", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(iv)
	if err != nil {
		return nil, fmt.Errorf("iv 不是有效的 Base64: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plaintext, err := gcm.Open(nil, nonce, sealed, []byte(aad))
	if err != nil {
		return nil, fmt.Errorf("憑證解密失敗（金鑰或 AAD 不符）: %w", err)
	}
	return plaintext, nil
}
