package step06_rsa

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"math/big"
	"network-labs/crypto/step05_dh"
)

// ErrNoModInverse 当 gcd(e, m) != 1（不存在模反元素）时返回。
var ErrNoModInverse = errors.New("rsa: modular inverse does not exist")

// ErrMessageOutOfRange 当教科书 RSA 的明文或密文不在 [0, N-1] 范围内时返回。
var ErrMessageOutOfRange = errors.New("rsa: value out of range [0, N-1]")

// RSAPublicKey 表示教科书 RSA 公钥 (N, E)。
type RSAPublicKey struct {
	N *big.Int
	E *big.Int
}

// RSAPrivateKey 表示教科书 RSA 私钥 (N, D)。
type RSAPrivateKey struct {
	N *big.Int
	D *big.Int
}

// RSAKeyPair 包含一对教科书 RSA 公私钥。
type RSAKeyPair struct {
	Public  *RSAPublicKey
	Private *RSAPrivateKey
}

// ModInverse 使用扩展欧几里得算法亲手计算 e 在模 m 下的模反元素 d，满足 (e*d) mod m == 1 且 0 <= d < m。
// 要求：
//   - 不要直接调用 big.Int.ModInverse；
//   - 不要原地修改传入的 e 和 m；
//   - 当 m <= 1 或 gcd(e, m) != 1 时返回 ErrNoModInverse。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestModInverse
func ModInverse(e, m *big.Int) (*big.Int, error) {
	// TODO (Step 6.1)
	state_a, state_b, old_x, x := &big.Int{}, &big.Int{}, big.NewInt(1), big.NewInt(0)
	zero := big.NewInt(0)
	one := big.NewInt(1)
	tmp := &big.Int{}
	rem, quo := &big.Int{}, &big.Int{}
	state_a.Set(e)
	state_b.Set(m)

	for {
		quo.DivMod(state_a, state_b, rem)
		state_a.Set(state_b)
		state_b.Set(rem)

		tmp.Mul(x, quo)
		tmp.Sub(old_x, tmp)
		old_x.Set(x)
		x.Set(tmp)

		if rem.Cmp(zero) == 0 {
			break
		}
	}

	if state_a.Cmp(one) != 0 {
		return nil, ErrNoModInverse
	}
	if old_x.Cmp(zero) < 0 {
		old_x.Mod(old_x, m)
		old_x.Add(old_x, m)
		old_x.Mod(old_x, m)
	}
	return old_x, nil
}

// GenerateKeyPair 根据给定的两个素数 p、q 和公钥指数 e，构造教科书 RSA 密钥对。
// 内部应计算 n = p*q、phi = (p-1)*(q-1)，并用你实现的 ModInverse(e, phi) 求出私钥 d。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestTextbookRSA
func GenerateKeyPair(p, q, e *big.Int) (*RSAKeyPair, error) {
	// TODO (Step 6.2)
	n, phi := &big.Int{}, &big.Int{}
	n.Mul(p, q)

	phi.Mul(new(big.Int).Sub(p, big.NewInt(1)), new(big.Int).Sub(q, big.NewInt(1)))

	d, err := ModInverse(e, phi)
	if err != nil {
		return nil, err
	}
	return &RSAKeyPair{
		&RSAPublicKey{n, e}, &RSAPrivateKey{n, d},
	}, nil
}

// EncryptTextbook 计算教科书 RSA 加密：c = m^E mod N。
// 若 m < 0 或 m >= N，返回 ErrMessageOutOfRange。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestTextbookRSA
func EncryptTextbook(pub *RSAPublicKey, m *big.Int) (*big.Int, error) {
	// TODO (Step 6.2)
	if m.Cmp(big.NewInt(0)) < 0 || m.Cmp(new(big.Int).Set(pub.N)) >= 0 {
		return nil, ErrMessageOutOfRange
	}
	return step05_dh.ModExp(m, pub.E, pub.N), nil
}

// DecryptTextbook 计算教科书 RSA 解密：m = c^D mod N。
// 若 c < 0 或 c >= N，返回 ErrMessageOutOfRange。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestTextbookRSA
func DecryptTextbook(priv *RSAPrivateKey, c *big.Int) (*big.Int, error) {
	// TODO (Step 6.2)
	if c.Cmp(big.NewInt(0)) < 0 || c.Cmp(new(big.Int).Set(priv.N)) >= 0 {
		return nil, ErrMessageOutOfRange
	}
	return step05_dh.ModExp(c, priv.D, priv.N), nil
}

// SignHash 对消息先做 SHA-256 哈希，再用私钥对哈希值做教科书 RSA 签名：sig = SHA256(msg)^D mod N。
// 注意：N 必须大于 256-bit 的哈希值（测试中会使用 >= 512-bit 的密钥）。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestTextbookRSASignAndMalleability
func SignHash(priv *RSAPrivateKey, msg []byte) (*big.Int, error) {
	// TODO (Step 6.3)
	sha256 := crypto.SHA256.New()
	_, err := sha256.Write(msg)
	if err != nil {
		return nil, err
	}

	return DecryptTextbook(priv, new(big.Int).SetBytes(sha256.Sum(nil)))
}

// VerifyHash 使用公钥验证教科书 RSA 签名：检查 sig^E mod N 是否等于 SHA256(msg)。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestTextbookRSASignAndMalleability
func VerifyHash(pub *RSAPublicKey, msg []byte, sig *big.Int) bool {
	// TODO (Step 6.3)
	sha256 := crypto.SHA256.New()
	sha256.Write(msg)
	expected := new(big.Int).SetBytes(sha256.Sum(nil))
	got, err := EncryptTextbook(pub, sig)
	if err != nil {
		return false
	}
	return expected.Cmp(got) == 0
}

// ForgeMultiplicativeCiphertext 复现教科书 RSA 的乘法延展性攻击：
// 在不知道明文 m 和私钥 d 的前提下，仅凭公开密文 c、公钥 pub 和倍数 factor，
// 构造新密文 c'，使得服务端解密 c' 后得到 (m * factor) mod N！
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestTextbookRSASignAndMalleability
func ForgeMultiplicativeCiphertext(pub *RSAPublicKey, c, factor *big.Int) *big.Int {
	// TODO (Step 6.3)
	modify := new(big.Int).Set(c)
	f1 := step05_dh.ModExp(factor, pub.E, pub.N)
	modify.Mul(modify, f1)
	return modify.Mod(modify, pub.N)
}

// SignPSS 使用 Go 标准库 crypto/rsa 的现代安全填充方案 RSA-PSS（配合 SHA-256）对 msg 签名。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestStdlibRSAPSS
func SignPSS(priv *rsa.PrivateKey, msg []byte) ([]byte, error) {
	// TODO (Step 6.4)
	sha256 := crypto.SHA256.New()
	sha256.Write(msg)
	return rsa.SignPSS(rand.Reader, priv, crypto.SHA256, sha256.Sum(nil), nil)
}

// VerifyPSS 使用 Go 标准库 crypto/rsa 的 RSA-PSS（配合 SHA-256）验证签名。
//
// 验收命令：go test -v ./crypto/step06_rsa -run TestStdlibRSAPSS
func VerifyPSS(pub *rsa.PublicKey, msg, sig []byte) error {
	// TODO (Step 6.4)
	sha256 := crypto.SHA256.New()
	sha256.Write(msg)
	return rsa.VerifyPSS(pub, crypto.SHA256, sha256.Sum(nil), sig, nil)
}
