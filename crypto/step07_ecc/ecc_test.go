package step07_ecc

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"math/big"
	"testing"
)

// TestToyCurvePointAdd 验收 Step 7.1：玩具素数域曲线的点验证、点加、倍点与标量乘。
// 运行命令：go test -v ./crypto/step07_ecc -run TestToyCurvePointAdd
func TestToyCurvePointAdd(t *testing.T) {
	c := DefaultToyCurve() // y^2 = x^3 + 2x + 2 (mod 17), G=(5,1), N=19

	if !c.IsOnCurve(c.G) {
		t.Fatalf("基点 G=(5,1) 应该在曲线上")
	}
	if !c.IsOnCurve(InfinityPoint()) {
		t.Fatalf("无穷远点应该视为在曲线上")
	}
	if c.IsOnCurve(Point{X: big.NewInt(5), Y: big.NewInt(2)}) {
		t.Fatalf("点 (5,2) 不在曲线上，IsOnCurve 应返回 false")
	}

	// 1. 倍点 2G = (6, 3)
	twoG := c.Add(c.G, c.G)
	want2G := Point{X: big.NewInt(6), Y: big.NewInt(3)}
	if !twoG.Equal(want2G) {
		t.Fatalf("2G = (%v, %v, inf=%v), want (6, 3)", twoG.X, twoG.Y, twoG.Infinity)
	}

	// 2. 点加 3G = 2G + G = (10, 6)
	threeG := c.Add(twoG, c.G)
	want3G := Point{X: big.NewInt(10), Y: big.NewInt(6)}
	if !threeG.Equal(want3G) {
		t.Fatalf("3G = (%v, %v, inf=%v), want (10, 6)", threeG.X, threeG.Y, threeG.Infinity)
	}

	// 3. 互为逆元：G + (-G) = O，其中 -G = (5, 16)
	negG := Point{X: big.NewInt(5), Y: big.NewInt(16)}
	if sum := c.Add(c.G, negG); !sum.Infinity {
		t.Fatalf("G + (-G) 应为无穷远点，got (%v, %v)", sum.X, sum.Y)
	}

	// 4. 标量乘验证：3*G == (10, 6)，且 19*G == O（绕完整个循环群）
	if got3G := c.ScalarMul(big.NewInt(3), c.G); !got3G.Equal(want3G) {
		t.Fatalf("ScalarMul(3, G) = (%v, %v), want (10, 6)", got3G.X, got3G.Y)
	}
	if got19G := c.ScalarMul(c.N, c.G); !got19G.Infinity {
		t.Fatalf("ScalarMul(19, G) 应回到无穷远点，got (%v, %v)", got19G.X, got19G.Y)
	}

	// 验证所有 k*G (1..18) 均落在曲线上
	for k := int64(1); k < 19; k++ {
		pt := c.ScalarMul(big.NewInt(k), c.G)
		if pt.Infinity || !c.IsOnCurve(pt) {
			t.Fatalf("%d*G 不在曲线上: (%v, %v, inf=%v)", k, pt.X, pt.Y, pt.Infinity)
		}
	}
}

// TestToyCurveECDH 验收 Step 7.2：在玩具曲线上亲眼见证 a*(b*G) == b*(a*G)。
// 运行命令：go test -v ./crypto/step07_ecc -run TestToyCurveECDH
func TestToyCurveECDH(t *testing.T) {
	c := DefaultToyCurve()
	aPriv := big.NewInt(7)
	bPriv := big.NewInt(13)

	aPub, bPub, sAlice, sBob := ToyECDH(c, aPriv, bPriv)
	if aPub.Infinity || bPub.Infinity || !c.IsOnCurve(aPub) || !c.IsOnCurve(bPub) {
		t.Fatalf("生成的公钥点无效: A=%+v, B=%+v", aPub, bPub)
	}
	if sAlice.Infinity || !sAlice.Equal(sBob) {
		t.Fatalf("ToyECDH 共享点不一致: Alice=%+v, Bob=%+v", sAlice, sBob)
	}
	// 验证共享点等于 (7*13 mod 19)*G = (91 mod 19)*G = 15*G
	want := c.ScalarMul(big.NewInt(15), c.G)
	if !sAlice.Equal(want) {
		t.Fatalf("共享点 = (%v, %v), want 15*G = (%v, %v)", sAlice.X, sAlice.Y, want.X, want.Y)
	}
	t.Logf("[Toy-ECDH 成功] A=(%v,%v), B=(%v,%v) ──► 共享点 S=(%v,%v)", aPub.X, aPub.Y, bPub.X, bPub.Y, sAlice.X, sAlice.Y)
}

// TestX25519KeyExchange 验收 Step 7.3：工业级 crypto/ecdh.X25519 + HKDF 会话密钥协商。
// 运行命令：go test -v ./crypto/step07_ecc -run TestX25519KeyExchange
func TestX25519KeyExchange(t *testing.T) {
	curve := ecdh.X25519()
	alicePriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bobPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	info := []byte("netlabs x25519 session key")
	keyAlice, err := X25519KeyExchange(alicePriv, bobPriv.PublicKey(), info, 32)
	if err != nil {
		t.Fatalf("Alice X25519KeyExchange failed: %v", err)
	}
	keyBob, err := X25519KeyExchange(bobPriv, alicePriv.PublicKey(), info, 32)
	if err != nil {
		t.Fatalf("Bob X25519KeyExchange failed: %v", err)
	}
	if len(keyAlice) != 32 || !bytes.Equal(keyAlice, keyBob) {
		t.Fatalf("X25519 派生会话密钥不一致或长度不对")
	}

	// 不同 info 应派生出完全不同的子密钥
	otherKey, err := X25519KeyExchange(alicePriv, bobPriv.PublicKey(), []byte("different info"), 32)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(keyAlice, otherKey) {
		t.Fatalf("不同 info 派生出的密钥不应相同")
	}
	t.Logf("[X25519 协商成功] 公钥仅 %d 字节，派生出 32 字节会话密钥: %x...", len(alicePriv.PublicKey().Bytes()), keyAlice[:8])
}

// TestECDSANonceReuseAttack 验收 Step 7.4：在真实 P-256 曲线上复现 ECDSA Nonce k 复用秒解私钥！
// 运行命令：go test -v ./crypto/step07_ecc -run TestECDSANonceReuseAttack
func TestECDSANonceReuseAttack(t *testing.T) {
	curve := elliptic.P256()
	n := curve.Params().N

	// 1. 生成一把真实 P-256 私钥
	victimPriv, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// 2. 受害者犯了致命错误：用同一个固定随机数 k 对两条不同消息签了名！
	reusedK, err := rand.Int(rand.Reader, new(big.Int).Sub(n, big.NewInt(1)))
	if err != nil {
		t.Fatal(err)
	}
	reusedK.Add(reusedK, big.NewInt(1))

	// 计算 r = (k*G).X mod n
	rx, _ := curve.ScalarBaseMult(reusedK.Bytes())
	r := new(big.Int).Mod(rx, n)
	kInv := new(big.Int).ModInverse(reusedK, n)

	signWithFixedK := func(msg []byte) (z, s *big.Int) {
		h := sha256.Sum256(msg)
		z = new(big.Int).SetBytes(h[:])
		// s = k^-1 * (z + r*d) mod n
		rd := new(big.Int).Mul(r, victimPriv.D)
		s = new(big.Int).Add(z, rd)
		s.Mul(s, kInv)
		s.Mod(s, n)
		return z, s
	}

	msg1 := []byte("PS3 firmware v3.55 official release")
	msg2 := []byte("PS3 game binary signature #2")
	z1, s1 := signWithFixedK(msg1)
	z2, s2 := signWithFixedK(msg2)

	// 先确认这两条签名用标准库 ecdsa.Verify 都是 100% 合法的！
	h1 := sha256.Sum256(msg1)
	h2 := sha256.Sum256(msg2)
	if !ecdsa.Verify(&victimPriv.PublicKey, h1[:], r, s1) || !ecdsa.Verify(&victimPriv.PublicKey, h2[:], r, s2) {
		t.Fatalf("测试内部构造的 ECDSA 签名不合法")
	}

	// 3. 攻击者完全不知道私钥 d 和随机数 k，仅凭两条公开签名 (r, s1) 和 (r, s2) 反推私钥！
	recoveredD, err := RecoverPrivateKeyFromReusedNonce(n, z1, z2, r, s1, s2)
	if err != nil {
		t.Fatalf("RecoverPrivateKeyFromReusedNonce failed: %v", err)
	}
	if recoveredD.Cmp(victimPriv.D) != 0 {
		t.Fatalf("恢复出的私钥与真实私钥不符!\ngot:  %x\nwant: %x", recoveredD, victimPriv.D)
	}

	// 4. 用还原出的私钥构造完整 ecdsa.PrivateKey，伪造一条任意消息的合法签名！
	forgedKey := &ecdsa.PrivateKey{
		PublicKey: victimPriv.PublicKey,
		D:         recoveredD,
	}
	evilMsg := []byte("boot homebrew unsigned OS on PS3!")
	evilHash := sha256.Sum256(evilMsg)
	forgedR, forgedS, err := ecdsa.Sign(rand.Reader, forgedKey, evilHash[:])
	if err != nil {
		t.Fatal(err)
	}
	if !ecdsa.Verify(&victimPriv.PublicKey, evilHash[:], forgedR, forgedS) {
		t.Fatalf("用还原私钥伪造的签名未能通过 ecdsa.Verify")
	}

	t.Logf("[ECDSA Nonce 复用攻击成功] 仅凭 2 条签名 100%% 还原出 256-bit P-256 私钥，并成功伪造任意新签名！")
}
