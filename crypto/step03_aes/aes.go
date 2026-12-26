package step03_aes

import (
	"crypto/subtle"
	"errors"
	"slices"
)

type AES128 struct {
	roundKeys [11][16]byte
}

func (a *AES128) BlockSize() int {
	return 16
}

func (a *AES128) EncryptBlock(dst, src []byte) {
	s := &State{}
	copy(s[:], src)
	s.AddRoundKey(a.roundKeys[0])
	for i := 1; i < 10; i++ {
		s.SubBytes()
		s.ShiftRows()
		s.MixColumns()
		s.AddRoundKey(a.roundKeys[i])
	}
	s.SubBytes()
	s.ShiftRows()
	s.AddRoundKey(a.roundKeys[10])
	copy(dst, s[:])
}

func (d *AES128) DecryptBlock(dst, src []byte) {
	panic("todo")
}

func NewAES128(key []byte) (*AES128, error) {
	if len(key) != 16 {
		return nil, errors.New("aes key must be 16 bytes")
	}
	return &AES128{
		roundKeys: generateRoundKeys(key),
	}, nil
}

func generateRoundKeys(key []byte) (res [11][16]byte) {

	words := make([][4]byte, 44)
	for i := range 4 {
		copy(words[i][:], key[i*4:i*4+4])
	}
	for i := 4; i < 44; i++ {
		temp := words[i-1]
		if i%4 == 0 {
			temp[0], temp[1], temp[2], temp[3] = temp[1], temp[2], temp[3], temp[0]
			for j := range 4 {
				temp[j] = sBox[temp[j]]
			}
			temp[0] ^= rcon[i/4-1]
		}
		subtle.XORBytes(words[i][:], words[i-4][:], temp[:])
	}

	for i := range 11 {
		st := i * 4
		for j := range 4 {
			copy(res[i][j*4:j*4+4], words[st+j][:])
		}
	}
	return res
}

type State [16]byte

func (s *State) AddRoundKey(rk [16]byte) {
	subtle.XORBytes(s[:], s[:], rk[:])
}

func (s *State) SubBytes() {
	for i := range 16 {
		s[i] = sBox[s[i]]
	}
}
func (s *State) ShiftRows() {
	s[1], s[5], s[9], s[13] = s[5], s[9], s[13], s[1]
	s[2], s[6], s[10], s[14] = s[10], s[14], s[2], s[6]
	s[3], s[7], s[11], s[15] = s[15], s[3], s[7], s[11]
}

func xtime(b byte) byte {
	if b&0x80 != 0 {
		return (b << 1) ^ 0x1b
	}
	return b << 1
}

func mul(c, b byte) byte {
	switch c {
	case 1:
		return b
	case 2:
		return xtime(b)
	default:
		return xtime(b) ^ b
	}
}

func gfunc(l, r []byte) (res byte) {
	for i := range 4 {
		res = res ^ mul(l[i], r[i])
	}
	return
}

func (s *State) MixColumns() {
	mat := [4][4]byte{
		{2, 3, 1, 1},
		{1, 2, 3, 1},
		{1, 1, 2, 3},
		{3, 1, 1, 2},
	}

	for col := range 4 {
		r := slices.Clone(s[(col * 4):(col*4 + 4)])
		for row := range 4 {
			s[col*4+row] = gfunc(mat[row][:], r)
		}
	}

}
