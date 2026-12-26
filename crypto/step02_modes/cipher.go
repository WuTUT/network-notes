package step02_modes

import (
	"encoding/binary"
	"errors"

	"network-labs/crypto/step01_des"
)

// BlockCipher 抽象了一个固定块大小的分组密码（与 Go 标准库 crypto/cipher.Block 理念一致）。
// 将「分组密码算法（DES / AES）」与「工作模式（ECB / CBC / CTR）」解耦后，
// 你在 modes.go 中写的所有工作模式既能套在自己手写的 DES 上，也能无缝套在标准库的 AES 上。
type BlockCipher interface {
	BlockSize() int
	EncryptBlock(dst, src []byte)
	DecryptBlock(dst, src []byte)
}

// desAdapter 将你在 Step 1 手写的 uint64 版 DES 包装成面向 []byte 的 BlockCipher。
type desAdapter struct {
	key uint64
}

// NewDESBlockCipher 用 8 字节密钥构造一个基于 Step 1 手写 DES 的 BlockCipher。
func NewDESBlockCipher(key []byte) (BlockCipher, error) {
	if len(key) != 8 {
		return nil, errors.New("des key must be 8 bytes")
	}
	return &desAdapter{
		key: binary.BigEndian.Uint64(key),
	}, nil
}

func (d *desAdapter) BlockSize() int {
	return 8
}

func (d *desAdapter) EncryptBlock(dst, src []byte) {
	in := binary.BigEndian.Uint64(src[:8])
	out := step01_des.EncryptBlock(in, d.key)
	binary.BigEndian.PutUint64(dst[:8], out)
}

func (d *desAdapter) DecryptBlock(dst, src []byte) {
	in := binary.BigEndian.Uint64(src[:8])
	out := step01_des.DecryptBlock(in, d.key)
	binary.BigEndian.PutUint64(dst[:8], out)
}
