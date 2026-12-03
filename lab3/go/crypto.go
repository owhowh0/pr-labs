package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
)

const (
	kdfSalt       = "lan-chat-lab3"
	kdfIterations = 100_000
	aesKeySize    = 32
)

// deriveKey turns a human passphrase into a 32-byte AES-256 key using PBKDF2-SHA256.
func deriveKey(passphrase string) []byte {
	key, _ := pbkdf2.Key(sha256.New, passphrase, []byte(kdfSalt), kdfIterations, aesKeySize)
	return key
}

// encryptMsg encrypts plaintext with AES-256-GCM and a fresh random 12-byte nonce.
func encryptMsg(key []byte, plaintext string) (string, string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", "", err
	}

	sealed := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(nonce), base64.StdEncoding.EncodeToString(sealed), nil
}

// decryptMsg authenticates and decrypts Base64 nonce + ciphertext produced by encryptMsg.
func decryptMsg(key []byte, nonceB64, dataB64 string) (string, error) {
	nonce, err := base64.StdEncoding.DecodeString(nonceB64)
	if err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(nonce) != gcm.NonceSize() {
		return "", errors.New("invalid nonce size")
	}

	plain, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
