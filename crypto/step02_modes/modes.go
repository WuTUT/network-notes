package step02_modes

import (
	"errors"
)

// ErrInvalidPadding 在 PKCS#7 去填充遇到非法格式时返回。
var ErrInvalidPadding = errors.New("invalid pkcs7 padding")

// ErrInvalidBlockSize 在密文长度不是块大小整数倍、或 IV 长度不等于块大小时返回。
var ErrInvalidBlockSize = errors.New("invalid block or iv size")

// PKCS7Pad 对任意长度的 data 按 blockSize 进行 PKCS#7 填充，返回新切片（不修改原 data）。
// 验收命令：go test -v ./crypto/step02_modes -run TestPKCS7
func PKCS7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - len(data)%blockSize
	res := make([]byte, len(data))
	copy(res, data)
	for i := 0; i < padLen; i++ {
		res = append(res, byte(padLen))
	}
	return res
}

// PKCS7Unpad 校验并移除 data 末尾的 PKCS#7 填充。若填充非法，返回 ErrInvalidPadding。
// 验收命令：go test -v ./crypto/step02_modes -run TestPKCS7
func PKCS7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, ErrInvalidPadding
	}
	padLen := data[len(data)-1]
	if padLen == 0 || padLen > byte(blockSize) {
		return nil, ErrInvalidPadding
	}
	for i := len(data) - int(padLen); i < len(data); i++ {
		if data[i] != padLen {
			return nil, ErrInvalidPadding
		}
	}
	return data[:(len(data) - int(padLen))], nil

}

// EncryptECB 使用 ECB 模式 + PKCS#7 填充加密任意长度明文。
// 验收命令：go test -v ./crypto/step02_modes -run TestECB
func EncryptECB(c BlockCipher, plaintext []byte) []byte {
	paddingtext := PKCS7Pad(plaintext, c.BlockSize())
	padLen := len(paddingtext)
	ciphertext := make([]byte, padLen)
	for i := 0; i < padLen; i += c.BlockSize() {
		c.EncryptBlock(ciphertext[i:i+c.BlockSize()], paddingtext[i:i+c.BlockSize()])
	}
	return ciphertext
}

// DecryptECB 使用 ECB 模式解密密文并移除 PKCS#7 填充。
// 若密文长度为空或不是块大小整数倍，返回 ErrInvalidBlockSize；填充非法则返回 ErrInvalidPadding。
// 验收命令：go test -v ./crypto/step02_modes -run TestECB
func DecryptECB(c BlockCipher, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 || len(ciphertext)%c.BlockSize() != 0 {
		return nil, ErrInvalidPadding
	}
	paddingtext := make([]byte, len(ciphertext))
	for i := 0; i < len(ciphertext); i += c.BlockSize() {
		c.DecryptBlock(paddingtext[i:i+c.BlockSize()], ciphertext[i:i+c.BlockSize()])
	}
	return PKCS7Unpad(paddingtext, c.BlockSize())
}

func bytesXor(dst, src1, src2 []byte, blockLen int) {
	for i := 0; i < blockLen; i++ {
		dst[i] = src1[i] ^ src2[i]
	}
}

// EncryptCBC 使用 CBC 模式 + PKCS#7 填充加密任意长度明文。
// 若 len(iv) != c.BlockSize()，返回 ErrInvalidBlockSize。
// 验收命令：go test -v ./crypto/step02_modes -run TestCBC
func EncryptCBC(c BlockCipher, iv, plaintext []byte) ([]byte, error) {
	if len(iv) != c.BlockSize() {
		return nil, ErrInvalidBlockSize
	}
	paddingtext := PKCS7Pad(plaintext, c.BlockSize())
	padLen := len(paddingtext)
	ciphertext := make([]byte, padLen)
	lastchunk := iv[:]
	for i := 0; i < padLen; i += c.BlockSize() {
		paddingchunk := paddingtext[i : i+c.BlockSize()]
		if i != 0 {
			lastchunk = ciphertext[(i - c.BlockSize()):i]
		}
		bytesXor(paddingchunk, paddingchunk, lastchunk, c.BlockSize())
		c.EncryptBlock(ciphertext[i:i+c.BlockSize()], paddingchunk)
	}
	return ciphertext, nil
}

// DecryptCBC 使用 CBC 模式解密密文并移除 PKCS#7 填充。
// 若 len(iv) != c.BlockSize() 或密文长度为空/非块大小整数倍，返回 ErrInvalidBlockSize。
// 验收命令：go test -v ./crypto/step02_modes -run TestCBC
func DecryptCBC(c BlockCipher, iv, ciphertext []byte) ([]byte, error) {
	if len(iv) != c.BlockSize() || len(ciphertext) == 0 || len(ciphertext)%c.BlockSize() != 0 {
		return nil, ErrInvalidBlockSize
	}
	paddingtext := make([]byte, len(ciphertext))
	lastchunk := iv[:]
	for i := 0; i < len(ciphertext); i += c.BlockSize() {
		paddingchunk := paddingtext[i : i+c.BlockSize()]
		c.DecryptBlock(paddingchunk, ciphertext[i:i+c.BlockSize()])
		if i != 0 {
			lastchunk = ciphertext[(i - c.BlockSize()):i]
		}
		bytesXor(paddingchunk, paddingchunk, lastchunk, c.BlockSize())
	}
	return PKCS7Unpad(paddingtext, c.BlockSize())
}

// CryptCTR 使用 CTR（计数器）模式对任意长度的 input 进行加密或解密（加解密完全相同，无需填充）。
// 若 len(iv) != c.BlockSize()，返回 ErrInvalidBlockSize。
// 注意：不要原地修改调用方传入的 iv 切片。
// 验收命令：go test -v ./crypto/step02_modes -run TestCTR
func CryptCTR(c BlockCipher, iv, input []byte) ([]byte, error) {
	if len(iv) != c.BlockSize() {
		return nil, ErrInvalidBlockSize
	}
	cnt := make([]byte, len(iv))
	copy(cnt, iv)
	cryptCnt := make([]byte, c.BlockSize())
	cryptOutput := make([]byte, len(input))
	for i := 0; i < len(input); i += c.BlockSize() {
		curLen := c.BlockSize()
		if curLen+i > len(input) {
			curLen = len(input) - i
		}

		c.EncryptBlock(cryptCnt, cnt)
		bytesXor(cryptOutput[i:i+curLen], input[i:i+curLen], cryptCnt, curLen)
		for j := len(iv) - 1; j >= 0; j-- {
			cnt[j] += 1
			if cnt[j] != 0 {
				break
			}
		}
	}
	return cryptOutput, nil
}
