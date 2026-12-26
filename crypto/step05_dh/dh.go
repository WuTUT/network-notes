package step05_dh

import (
	"crypto/rand"
	"errors"
	"math/big"
	"network-labs/crypto/step04_aead"
)

// ErrInvalidPublicKey 当对端发来的 DH 公钥不在安全区间 [2, P-2] 内时返回（防御小子群攻击）。
var ErrInvalidPublicKey = errors.New("dh: invalid peer public key")

// ErrInvalidLength 当 HKDFExpand 请求的输出长度非法（< 0 或 > 255*32）时返回。
var ErrInvalidLength = errors.New("hkdf: invalid output length")

// DHParams 保存 Diffie-Hellman 公开参数：大素数 P 与生成元 G。
type DHParams struct {
	P *big.Int
	G *big.Int
}

// DHKeyPair 保存一对 DH 密钥：私钥 Private 与公钥 Public = G^Private mod P。
type DHKeyPair struct {
	Private *big.Int
	Public  *big.Int
}

// RFC3526Group14 返回工业标准的 2048-bit MODP Group 14 公开参数（RFC 3526 Section 3）。
func RFC3526Group14() *DHParams {
	const pHex = "" +
		"FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
		"29024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
		"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245" +
		"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
		"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3D" +
		"C2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F" +
		"83655D23DCA3AD961C62F356208552BB9ED529077096966D" +
		"670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B" +
		"E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9" +
		"DE2BCBF6955817183995497CEA956AE515D2261898FA0510" +
		"15728E5A8AACAA68FFFFFFFFFFFFFFFF"
	p, ok := new(big.Int).SetString(pHex, 16)
	if !ok {
		panic("invalid RFC3526 Group 14 prime")
	}
	return &DHParams{
		P: p,
		G: big.NewInt(2),
	}
}

// ModExp 使用平方-乘算法（Binary Exponentiation）亲手计算 (base^exp) mod mod。
// 要求：
//   - 不要直接调用 big.Int.Exp；
//   - 不要原地修改传入的 base、exp、mod；
//   - 正确处理边界：mod == 1 返回 0；exp == 0（且 mod > 1）返回 1。
//
// 验收命令：go test -v ./crypto/step05_dh -run TestModExp
func ModExp(base, exp, mod *big.Int) *big.Int {
	// TODO (Step 5.1)
	one := big.NewInt(1)
	zero := big.NewInt(0)

	if mod.Cmp(one) == 0 {
		return zero
	}

	if exp.Cmp(zero) == 0 {
		return big.NewInt(1)
	}
	b := big.NewInt(0)
	result := big.NewInt(1)
	b.Mod(base, mod)

	for i := range exp.BitLen() {
		if exp.Bit(i) == 1 {
			result.Mul(result, b)
			result.Mod(result, mod)
		}
		b.Mul(b, b)
		b.Mod(b, mod)

	}
	return result
}

// GenerateKeyPair 在给定 DH 参数下生成随机私钥（区间 [2, P-2]）并计算对应公钥。
//
// 验收命令：go test -v ./crypto/step05_dh -run TestDHKeyExchange
func GenerateKeyPair(params *DHParams) (*DHKeyPair, error) {
	// TODO (Step 5.2)
	res := &DHKeyPair{
		big.NewInt(0),
		big.NewInt(0),
	}

	neg3 := big.NewInt(-3)
	var maxRand big.Int
	maxRand.Add(params.P, neg3)
	r, err := rand.Int(rand.Reader, &maxRand)
	if err != nil {
		return nil, err
	}
	two := big.NewInt(2)
	res.Private.Add(r, two)
	res.Public = ModExp(params.G, res.Private, params.P)
	return res, nil
}

// ComputeSharedSecret 计算共享秘密 peerPub^myPriv mod P。
// 必须先校验 peerPub 满足 2 <= peerPub <= P-2，否则返回 ErrInvalidPublicKey。
//
// 验收命令：go test -v ./crypto/step05_dh -run TestDHKeyExchange
func ComputeSharedSecret(params *DHParams, myPriv, peerPub *big.Int) (*big.Int, error) {
	// TODO (Step 5.2)
	two := big.NewInt(2)
	var p2 big.Int
	p2.Sub(params.P, two)
	if peerPub.Cmp(two) == -1 || peerPub.Cmp(&p2) == 1 {
		return nil, ErrInvalidPublicKey
	}
	return ModExp(peerPub, myPriv, params.P), nil
}

// HKDFExtract 实现 RFC 5869 的 Extract 阶段：PRK = HMAC-SHA256(salt, ikm)。
// 当 salt 为空时，视为 32 字节全 0；复用你 Step 4 手写的 step04_aead.HMACSHA256。
//
// 验收命令：go test -v ./crypto/step05_dh -run TestHKDF
func HKDFExtract(salt, ikm []byte) []byte {
	if len(salt) == 0 {
		salt = make([]byte, 32)
	}
	return step04_aead.HMACSHA256(salt, ikm)
}

// HKDFExpand 实现 RFC 5869 的 Expand 阶段，从 PRK 与上下文 info 派生出指定字节长度的密钥。
// 复用 step04_aead.HMACSHA256；length < 0 或 length > 255*32 时返回 ErrInvalidLength。
//
// 验收命令：go test -v ./crypto/step05_dh -run TestHKDF
func HKDFExpand(prk, info []byte, length int) ([]byte, error) {
	if length < 0 || length > 255*32 {
		return nil, ErrInvalidLength
	}
	if length == 0 {
		return []byte{}, nil
	}
	var prev []byte
	res := make([]byte, 0, length)
	for i := 1; len(res) < length; i++ {
		input := make([]byte, 0, len(prev)+len(info)+1)
		input = append(input, prev...)
		input = append(input, info...)
		input = append(input, byte(i))
		prev = step04_aead.HMACSHA256(prk, input)
		res = append(res, prev...)
	}
	return res[:length], nil
}

// MITMResult 记录中间人 Eve 劫持纯 DH 频道后的攻击成果。
type MITMResult struct {
	EvePub             *big.Int // Eve 冒充双方发送出去的公钥
	InterceptedPlain   []byte   // Eve 解密截获到的 Alice 原始明文
	TamperedCiphertext []byte   // Eve 篡改明文并用 K_BE 重新 AES-GCM 加密后发给 Bob 的密文
}

// MITMAttack 模拟主动中间人 Eve 攻破 Alice 与 Bob 的纯 DH + HKDF + AES-GCM 信道：
//   - 场景：Alice 已发来公钥 alicePub，Bob 已发来公钥 bobPub，Eve 把两者全部替换成自己的公钥 EvePub；
//   - 随后 Alice 以为在和 Bob 通信，用派生密钥 K_AE + nonce（无 AAD）加密发出 aliceCiphertext；
//   - Eve 需要：
//     1. 利用自己的私钥分别与 alicePub、bobPub 算出共享秘密，并用 HKDF(salt=nil, info=hkdfInfo, len=16)
//     派生出两把 16 字节 AES-128-GCM 密钥 K_AE 与 K_BE；
//     2. 用 K_AE 解密 aliceCiphertext 得到 Alice 原始明文（存入 InterceptedPlain）；
//     3. 用 K_BE 与相同的 nonce（无 AAD）加密 tamperedPlain，得到 TamperedCiphertext 发给 Bob！
//
// 提示：可直接复用 step04_aead.SealAESGCM / OpenAESGCM（或标准库 crypto/aes + crypto/cipher）。
// 验收命令：go test -v ./crypto/step05_dh -run TestDHMITM
func MITMAttack(
	params *DHParams,
	alicePub, bobPub *big.Int,
	evePair *DHKeyPair,
	hkdfInfo []byte,
	nonce []byte,
	aliceCiphertext []byte,
	tamperedPlain []byte,
) (*MITMResult, error) {
	res := &MITMResult{
		EvePub: evePair.Public,
	}
	eveSharedWithAlice, err := ComputeSharedSecret(params, evePair.Private, alicePub)
	if err != nil {
		return nil, err
	}
	eveSharedWithBob, err := ComputeSharedSecret(params, evePair.Private, bobPub)
	if err != nil {
		return nil, err
	}
	kAE, err := HKDFExpand(HKDFExtract(nil, eveSharedWithAlice.Bytes()), hkdfInfo, 16)
	if err != nil {
		return nil, err
	}
	res.InterceptedPlain, err = step04_aead.OpenAESGCM(kAE, nonce, aliceCiphertext, nil)
	if err != nil {
		return nil, err
	}
	kBE, err := HKDFExpand(HKDFExtract(nil, eveSharedWithBob.Bytes()), hkdfInfo, 16)
	if err != nil {
		return nil, err
	}
	res.TamperedCiphertext, err = step04_aead.SealAESGCM(kBE, nonce, tamperedPlain, nil)
	if err != nil {
		return nil, err
	}
	return res, nil
}
