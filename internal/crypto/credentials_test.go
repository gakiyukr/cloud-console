package crypto

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	plaintext := []byte(`{"accessKeyId":"AKIATEST","secretAccessKey":"secret"}`)
	ciphertext, iv, err := Encrypt(key, plaintext, AWSAAD)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if ciphertext == "" || iv == "" {
		t.Fatal("ciphertext/iv 不可為空")
	}
	if _, err := base64.StdEncoding.DecodeString(ciphertext); err != nil {
		t.Fatalf("ciphertext 不是標準 Base64: %v", err)
	}
	got, err := Decrypt(key, ciphertext, iv, AWSAAD)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("明文不符: got %q want %q", got, plaintext)
	}
}

func TestDecryptRejectsWrongAAD(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	ciphertext, iv, err := Encrypt(key, []byte("secret"), AWSAAD)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decrypt(key, ciphertext, iv, OCIAAD); err == nil {
		t.Fatal("AAD 不符應解密失敗")
	}
}

func TestDecodeKeyValidation(t *testing.T) {
	if _, err := DecodeKey("not-base64"); err == nil {
		t.Fatal("非法 Base64 應失敗")
	}
	short := base64.StdEncoding.EncodeToString([]byte("short"))
	if _, err := DecodeKey(short); err == nil {
		t.Fatal("長度不足應失敗")
	}
	valid := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	if _, err := DecodeKey(valid); err != nil {
		t.Fatalf("合法金鑰失敗: %v", err)
	}
}
