package step07_ecc

import (
	"crypto/ecdh"
	"errors"
	"math/big"
	"network-labs/crypto/step05_dh"
)

// Point 表示有限域椭圆曲线上的一个点 (X, Y)，或无穷远点（零元，Infinity == true）。
type Point struct {
	X        *big.Int
	Y        *big.Int
	Infinity bool
}

// InfinityPoint 返回椭圆曲线的无穷远点（加法零元 O）。
func InfinityPoint() Point {
	return Point{Infinity: true}
}

// Equal 判断两个椭圆曲线点是否相等。
func (p Point) Equal(other Point) bool {
	if p.Infinity && other.Infinity {
		return true
	}
	if p.Infinity != other.Infinity {
		return false
	}
	return p.X.Cmp(other.X) == 0 && p.Y.Cmp(other.Y) == 0
}

// ToyCurve 定义素数域 F_p 上的短 Weierstrass 椭圆曲线：y^2 ≡ x^3 + A*x + B (mod P)。
type ToyCurve struct {
	P *big.Int // 素数模数
	A *big.Int // 一次项系数
	B *big.Int // 常数项
	G Point    // 基点（生成元）
	N *big.Int // 基点 G 的阶（满足 N*G = O）
}

// DefaultToyCurve 返回经典教学曲线 y^2 ≡ x^3 + 2x + 2 (mod 17)，基点 G=(5,1)，阶 N=19。
func DefaultToyCurve() *ToyCurve {
	return &ToyCurve{
		P: big.NewInt(17),
		A: big.NewInt(2),
		B: big.NewInt(2),
		G: Point{X: big.NewInt(5), Y: big.NewInt(1)},
		N: big.NewInt(19),
	}
}

// IsOnCurve 判断点 pt 是否满足曲线方程 y^2 ≡ x^3 + A*x + B (mod P)。
// 无穷远点视为在曲线上。
//
// 验收命令：go test -v ./crypto/step07_ecc -run TestToyCurvePointAdd
func (c *ToyCurve) IsOnCurve(pt Point) bool {
	if pt.Infinity {
		return true
	}
	lhs := new(big.Int).Mul(pt.Y, pt.Y)
	lhs.Mod(lhs, c.P)

	x3 := new(big.Int).Mul(pt.X, pt.X)
	x3.Mul(x3, pt.X)
	ax := new(big.Int).Mul(c.A, pt.X)
	rhs := new(big.Int).Add(x3, ax)
	rhs.Add(rhs, c.B)
	rhs.Mod(rhs, c.P)

	return lhs.Cmp(rhs) == 0
}

// Add 计算曲线上两点之和 p1 + p2（涵盖无穷远点、互为逆元、倍点 p1==p2 与一般点加 p1!=p2）。
//
// 验收命令：go test -v ./crypto/step07_ecc -run TestToyCurvePointAdd
func (c *ToyCurve) Add(p1, p2 Point) Point {
	if p1.Infinity {
		return p2
	}
	if p2.Infinity {
		return p1
	}

	// 若 x1 == x2 且 (y1 + y2) ≡ 0 (mod P)，两点互为逆元（或切线垂直），和为无穷远点
	if p1.X.Cmp(p2.X) == 0 {
		ySum := new(big.Int).Add(p1.Y, p2.Y)
		ySum.Mod(ySum, c.P)
		if ySum.Sign() == 0 {
			return InfinityPoint()
		}
	}

	var num, den *big.Int
	if p1.Equal(p2) {
		// 倍点斜率：lambda = (3*x1^2 + A) * (2*y1)^(-1) mod P
		num = new(big.Int).Mul(p1.X, p1.X)
		num.Mul(num, big.NewInt(3))
		num.Add(num, c.A)

		den = new(big.Int).Mul(p1.Y, big.NewInt(2))
	} else {
		// 点加斜率：lambda = (y2 - y1) * (x2 - x1)^(-1) mod P
		num = new(big.Int).Sub(p2.Y, p1.Y)
		den = new(big.Int).Sub(p2.X, p1.X)
	}

	den.Mod(den, c.P)
	denInv := new(big.Int).ModInverse(den, c.P)
	if denInv == nil {
		return InfinityPoint()
	}

	lambda := new(big.Int).Mul(num, denInv)
	lambda.Mod(lambda, c.P)

	// x3 = (lambda^2 - x1 - x2) mod P
	x3 := new(big.Int).Mul(lambda, lambda)
	x3.Sub(x3, p1.X)
	x3.Sub(x3, p2.X)
	x3.Mod(x3, c.P)

	// y3 = (lambda*(x1 - x3) - y1) mod P
	y3 := new(big.Int).Sub(p1.X, x3)
	y3.Mul(y3, lambda)
	y3.Sub(y3, p1.Y)
	y3.Mod(y3, c.P)

	return Point{X: x3, Y: y3}
}

// ScalarMul 使用倍点-相加算法（Double-and-Add）计算标量乘 k * pt。
// 当 k == 0 或 pt.Infinity == true 时返回无穷远点。
//
// 验收命令：go test -v ./crypto/step07_ecc -run TestToyCurvePointAdd
func (c *ToyCurve) ScalarMul(k *big.Int, pt Point) Point {
	if k.Sign() == 0 || pt.Infinity {
		return InfinityPoint()
	}
	res := InfinityPoint()
	cur := pt
	for i := range k.BitLen() {
		if k.Bit(i) == 1 {
			res = c.Add(res, cur)
		}
		cur = c.Add(cur, cur)
	}
	return res
}

// ToyECDH 在玩具曲线上给定 Alice 私钥 aPriv 和 Bob 私钥 bPriv：
// 返回 Alice 公钥 A = a*G、Bob 公钥 B = b*G，以及两边各自算出的共享点 sAlice = a*B 和 sBob = b*A。
//
// 验收命令：go test -v ./crypto/step07_ecc -run TestToyCurveECDH
func ToyECDH(curve *ToyCurve, aPriv, bPriv *big.Int) (aPub, bPub, sAlice, sBob Point) {
	// TODO (Step 7.2)
	aPub = curve.ScalarMul(aPriv, curve.G)
	bPub = curve.ScalarMul(bPriv, curve.G)
	sAlice = curve.ScalarMul(aPriv, bPub)
	sBob = curve.ScalarMul(bPriv, aPub)
	return
}

// X25519KeyExchange 使用 Go 标准库 crypto/ecdh.X25519() 与你 Step 5 的 HKDF：
// 对给定己方私钥 myPriv 和对端公钥 peerPub，算出 32 字节共享秘密后，
// 用 HKDFExtract(nil, shared) + HKDFExpand(prk, info, keyLen) 派生出最终对称会话密钥。
//
// 验收命令：go test -v ./crypto/step07_ecc -run TestX25519KeyExchange
func X25519KeyExchange(myPriv *ecdh.PrivateKey, peerPub *ecdh.PublicKey, info []byte, keyLen int) ([]byte, error) {
	// TODO (Step 7.3)
	shared, err := myPriv.ECDH(peerPub)
	if err != nil {
		return nil, err
	}
	prk := step05_dh.HKDFExtract(nil, shared)
	return step05_dh.HKDFExpand(prk, info, keyLen)
}

var ErrNoModInverse = errors.New("ecdsa: modular inverse does not exist")

// ErrMessageOutOfRange 当教科书 RSA 的明文或密文不在 [0, N-1] 范围内时返回。
var ErrMessageOutOfRange = errors.New("ecdsa: Invalid param")

// RecoverPrivateKeyFromReusedNonce 复现 ECDSA Nonce k 复用攻击（索尼 PS3 惨案）：
// 已知曲线阶 n，两条不同消息的哈希整数 z1、z2，以及用同一个随机数 k 签出的两条签名 (r, s1) 和 (r, s2)，
// 在模 n 下解出随机数 k 与完整私钥 d（范围 [1, n-1]）。
// 若 s1 == s2 或所需模反元素不存在，返回错误。
//
// 验收命令：go test -v ./crypto/step07_ecc -run TestECDSANonceReuseAttack
func RecoverPrivateKeyFromReusedNonce(n, z1, z2, r, s1, s2 *big.Int) (*big.Int, error) {
	if s1.Cmp(s2) == 0 {
		return nil, ErrMessageOutOfRange
	}
	diffS := new(big.Int).Sub(s1, s2)
	diffS.Mod(diffS, n)

	if diffS.ModInverse(diffS, n) == nil {
		return nil, ErrNoModInverse
	}
	diffZ := new(big.Int).Sub(z1, z2)
	k := new(big.Int)
	k.Mul(diffS, diffZ)
	k.Mod(k, n)
	k.Mul(s1, k)
	k.Mod(k, n)
	k.Sub(k, z1)
	inv_r := new(big.Int).ModInverse(r, n)
	if inv_r == nil {
		return nil, ErrNoModInverse
	}
	k.Mul(k, inv_r)
	k.Mod(k, n)
	return k, nil
}
