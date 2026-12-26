package step04_aead

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"network-labs/crypto/step02_modes"
	"network-labs/crypto/step03_aes"
	"slices"
)

// ErrAuthFailed 在 MAC / AEAD 认证标签校验失败时返回（意味着密文、IV、AAD 或 Tag 遭到篡改）。
var ErrAuthFailed = errors.New("aead: authentication failed")

// TamperCTR 在不掌握密钥的前提下，对 CTR 密文的指定区间 [offset : offset+len(knownPlain)] 实施比特翻转攻击，
// 使服务端正常解密后，该区间明文从 knownPlain 精准变为 targetPlain。
// 注意：不要原地修改传入的 ciphertext，返回篡改后的新切片。
//
// 验收命令：go test -v ./crypto/step04_aead -run TestCTRBitFlipping
func TamperCTR(ciphertext []byte, offset int, knownPlain, targetPlain []byte) []byte {
	fakeciphtertext := slices.Clone(ciphertext)
	subtle.XORBytes(fakeciphtertext[offset:offset+len(knownPlain)], knownPlain, targetPlain)
	subtle.XORBytes(fakeciphtertext[offset:offset+len(knownPlain)], fakeciphtertext[offset:offset+len(knownPlain)], ciphertext[offset:offset+len(knownPlain)])
	return fakeciphtertext
}

// HMACSHA256 按照 RFC 2104 亲手实现基于 SHA-256 的 HMAC（仅使用 crypto/sha256，不调用 crypto/hmac），
// 返回 32 字节认证标签。
//
// 验收命令：go test -v ./crypto/step04_aead -run TestHMACSHA256
func HMACSHA256(key, msg []byte) []byte {
	var normKey, ipadKey, opadKey [64]byte
	if len(key) > 64 {
		sum := sha256.Sum256(key)
		copy(normKey[:], sum[:])
	} else {
		copy(normKey[:], key)
	}
	for i := range 64 {
		ipadKey[i] = normKey[i] ^ 0x36
		opadKey[i] = normKey[i] ^ 0x5c
	}
	inner := sha256.New()
	inner.Write(ipadKey[:])
	inner.Write(msg)
	innerResult := inner.Sum(nil)
	outer := sha256.New()
	outer.Write(opadKey[:])
	outer.Write(innerResult)
	outerResult := outer.Sum(nil)
	return outerResult
}

// SealEtM 使用「Encrypt-then-MAC」组装你自己的 AEAD：
//  1. 加密：用你 Step 3 手写的 AES-128 + Step 2 手写的 CryptCTR 加密 plaintext（encKey 为 16 字节，iv 为 16 字节）；
//  2. 认证：用你 Step 4.2 手写的 HMACSHA256 对 (iv || aad || ciphertext || uint64BE(len(aad)) || uint64BE(len(ciphertext))) 计算 32 字节 tag；
//  3. 返回：ciphertext || tag。
//
// 验收命令：go test -v ./crypto/step04_aead -run TestEncryptThenMAC
func SealEtM(encKey, macKey, iv, plaintext, aad []byte) ([]byte, error) {
	aes, err := step03_aes.NewAES128(encKey)
	if err != nil {
		return nil, err
	}
	ciphertext, err := step02_modes.CryptCTR(aes, iv, plaintext)
	if err != nil {
		return nil, err
	}
	var tailtext [16]byte
	binary.BigEndian.PutUint64(tailtext[0:8], uint64(len(aad)))
	binary.BigEndian.PutUint64(tailtext[8:16], uint64(len(ciphertext)))

	tag := HMACSHA256(macKey, slices.Concat(iv, aad, ciphertext, tailtext[:]))
	ciphertext = append(ciphertext, tag...)
	return ciphertext, nil
}

// OpenEtM 验证并解密由 SealEtM 生成的密文包（ciphertext || tag）：
//  1. 必须「先验签、再解密」，并使用 subtle.ConstantTimeCompare 比对 32 字节 tag；
//  2. 只要长度不足 32 字节或 tag 不匹配，立即返回 ErrAuthFailed（绝不执行解密）；
//  3. 验签通过后再用你的 AES-128-CTR 解密返回明文。
//
// 验收命令：go test -v ./crypto/step04_aead -run TestEncryptThenMAC
func OpenEtM(encKey, macKey, iv, sealed, aad []byte) ([]byte, error) {
	if len(sealed) <= 32 {
		return nil, ErrAuthFailed
	}
	ciphertext, tag := sealed[0:len(sealed)-32], sealed[len(sealed)-32:]
	var tailtext [16]byte

	binary.BigEndian.PutUint64(tailtext[0:8], uint64(len(aad)))
	binary.BigEndian.PutUint64(tailtext[8:16], uint64(len(ciphertext)))

	expectTag := HMACSHA256(macKey, slices.Concat(iv, aad, ciphertext, tailtext[:]))
	if subtle.ConstantTimeCompare(tag, expectTag) == 0 {
		return nil, ErrAuthFailed
	}
	aes, err := step03_aes.NewAES128(encKey)
	if err != nil {
		return nil, err
	}
	return step02_modes.CryptCTR(aes, iv, ciphertext)
}

func initAEAD(key, nonce []byte) (cipher.AEAD, error) {
	aes, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(aes)
	if len(nonce) != aead.NonceSize() {
		return nil, errors.New("nonce len invalid")
	}
	return aead, err
}

// SealAESGCM 使用 Go 标准库 crypto/aes + crypto/cipher.NewGCM 进行标准 AES-GCM 加密与认证。
// nonce 必须为 12 字节，返回 ciphertext || tag(16字节)。
//
// 验收命令：go test -v ./crypto/step04_aead -run TestAESGCM
func SealAESGCM(key, nonce, plaintext, aad []byte) ([]byte, error) {

	aead, err := initAEAD(key, nonce)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nonce, plaintext, aad), nil
}

// OpenAESGCM 使用 Go 标准库 AES-GCM 验签并解密。若验签失败，返回 ErrAuthFailed。
//
// 验收命令：go test -v ./crypto/step04_aead -run TestAESGCM
func OpenAESGCM(key, nonce, sealed, aad []byte) ([]byte, error) {
	aead, err := initAEAD(key, nonce)
	if err != nil {
		return nil, err
	}
	dst, err := aead.Open(nil, nonce, sealed, aad)
	if err != nil {
		return nil, ErrAuthFailed
	}
	return dst, nil
}
