package step08_minitls

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"network-labs/crypto/step04_aead"
	"network-labs/crypto/step05_dh"
	"net"
	"time"
)

// ErrCertVerifyFailed 当服务端的 CertificateVerify 签名校验失败（例如遭遇 MITM 篡改公钥）时返回。
var ErrCertVerifyFailed = errors.New("minitls: certificate verify signature failed")

// ClientHello 是客户端发出的第一条握手消息（明文传输，包含 SNI 域名与临时 X25519 公钥）。
type ClientHello struct {
	ServerName   string   `json:"server_name"`
	ClientRandom [32]byte `json:"client_random"`
	KeySharePub  []byte   `json:"key_share_pub"`
}

// ServerHello 是服务端返回的临时密钥交换参数。
type ServerHello struct {
	ServerRandom [32]byte `json:"server_random"`
	KeySharePub  []byte   `json:"key_share_pub"`
}

// ServerFlight 打包了 TLS 1.3 服务端 1-RTT 响应的核心三件套：ServerHello + X.509 证书 + 握手签名。
type ServerFlight struct {
	Hello         ServerHello `json:"hello"`
	CertDER       []byte      `json:"cert_der"`
	CertVerifySig []byte      `json:"cert_verify_sig"`
}

// SessionKeys 保存一次握手派生出的双向独立对称密钥与基础 IV（AES-128-GCM: 16B Key + 12B IV）。
type SessionKeys struct {
	ClientWriteKey []byte
	ServerWriteKey []byte
	ClientWriteIV  []byte
	ServerWriteIV  []byte
}

// MiniTLSConn 表示完成 1-RTT 握手后的双向加密连接。
type MiniTLSConn struct {
	conn     net.Conn
	writeKey []byte
	writeIV  []byte
	writeSeq uint64
	readKey  []byte
	readIV   []byte
	readSeq  uint64
	Keys     *SessionKeys // 暴露给测试用于验证前向保密（每次握手派生不同密钥）
}

// ---------- 已提供的帧读写与密码学辅助函数（无需修改） ----------

// WriteFrame 以 4 字节大端长度头 + 原始字节的方式写入一帧数据。
func WriteFrame(w io.Writer, payload []byte) error {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame 读取一帧由 WriteFrame 写出的数据。
func ReadFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > 4*1024*1024 {
		return nil, errors.New("minitls: frame too large")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// WriteJSON 将握手消息序列化为 JSON 并以带长度头帧写出。
func WriteJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFrame(w, b)
}

// ReadJSON 读取一帧 JSON 握手消息并反序列化到 v。
func ReadJSON(r io.Reader, v any) error {
	b, err := ReadFrame(r)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// ComputeTranscriptHash 计算握手消息 (ClientHello || ServerHello) 的确定性 SHA-256 摘要（32 字节）。
func ComputeTranscriptHash(ch ClientHello, sh ServerHello) []byte {
	chBytes, _ := json.Marshal(ch)
	shBytes, _ := json.Marshal(sh)
	h := sha256.New()
	h.Write(chBytes)
	h.Write(shBytes)
	return h.Sum(nil)
}

// RecordNonce 按照 TLS 1.3 规范构造每条记录唯一的 12 字节 Nonce：
// 将 64 位大端序号 seq 异或到 12 字节 baseIV 的后 8 字节上。
func RecordNonce(baseIV []byte, seq uint64) []byte {
	nonce := make([]byte, 12)
	copy(nonce, baseIV)
	var seqBytes [8]byte
	binary.BigEndian.PutUint64(seqBytes[:], seq)
	for i := 0; i < 8; i++ {
		nonce[4+i] ^= seqBytes[i]
	}
	return nonce
}

// ---------- 以下为待你实现的 4 个微步骤 ----------

// GenerateSelfSignedCA 生成一个 P-256 自签名 Root CA 证书及对应私钥。
//
// 验收命令：go test -v ./crypto/step08_minitls -run TestCAAndServerCert
func GenerateSelfSignedCA(commonName string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	// TODO (Step 8.1)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: commonName,
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	cer, err := x509.ParseCertificate(der)
	return cer, priv, err
}

// IssueServerCert 使用 CA 证书与 CA 私钥，为指定域名 dnsName 签发一张 P-256 服务端叶证书（返回 DER 字节与服务端私钥）。
//
// 验收命令：go test -v ./crypto/step08_minitls -run TestCAAndServerCert
func IssueServerCert(caCert *x509.Certificate, caKey *ecdsa.PrivateKey, dnsName string) (certDER []byte, serverPriv *ecdsa.PrivateKey, err error) {
	// TODO (Step 8.1)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		DNSNames:              []string{dnsName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  false,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &priv.PublicKey, caKey)
	return der, priv, err
}

// VerifyServerCert 使用受信任的 rootCA 校验证书 certDER 的签名链，并核对其 SAN 域名匹配 serverName。
//
// 验收命令：go test -v ./crypto/step08_minitls -run TestCAAndServerCert
func VerifyServerCert(certDER []byte, rootCA *x509.Certificate, serverName string) (*x509.Certificate, error) {
	// TODO (Step 8.2)
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(rootCA)
	chains, err := cert.Verify(x509.VerifyOptions{
		DNSName:   serverName,
		Roots:     roots,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return nil, err
	}
	return chains[0][0], nil
}

// DeriveSessionKeys 使用你 Step 5 的 HKDF（step05_dh.HKDFExtract / HKDFExpand），
// 从 X25519 共享秘密 sharedSecret 与握手摘要 transcriptHash 派生出双向独立的 16 字节 AES-128-GCM 密钥与 12 字节基础 IV。
//
// 验收命令：go test -v ./crypto/step08_minitls -run TestDeriveSessionKeys
func DeriveSessionKeys(sharedSecret, transcriptHash []byte) (*SessionKeys, error) {
	// TODO (Step 8.3)
	prk := step05_dh.HKDFExtract(nil, sharedSecret)
	sk := &SessionKeys{}
	var err error
	sk.ClientWriteKey, err = step05_dh.HKDFExpand(prk, append([]byte("mini-tls13 c write key"), transcriptHash...), 16)
	if err != nil {
		return nil, err
	}
	sk.ClientWriteIV, err = step05_dh.HKDFExpand(prk, append([]byte("mini-tls13 c write iv"), transcriptHash...), 12)
	if err != nil {
		return nil, err
	}
	sk.ServerWriteKey, err = step05_dh.HKDFExpand(prk, append([]byte("mini-tls13 s write key"), transcriptHash...), 16)
	if err != nil {
		return nil, err
	}
	sk.ServerWriteIV, err = step05_dh.HKDFExpand(prk, append([]byte("mini-tls13 s write iv"), transcriptHash...), 12)
	if err != nil {
		return nil, err
	}
	return sk, nil
}

// ServerHandshake 在 conn 上执行 Mini-TLS 1.3 服务端 1-RTT 握手，返回已就绪的加密连接。
//
// 验收命令：go test -race -v ./crypto/step08_minitls -run TestMiniTLSHandshakeAndRecord
func ServerHandshake(conn net.Conn, certDER []byte, serverPriv *ecdsa.PrivateKey) (*MiniTLSConn, error) {
	// TODO (Step 8.4)
	clientHello := &ClientHello{}
	err := ReadJSON(conn, clientHello)
	if err != nil {
		return nil, err
	}
	cPub, err := ecdh.X25519().NewPublicKey(clientHello.KeySharePub)
	if err != nil {
		return nil, err
	}
	sPriv, _ := ecdh.X25519().GenerateKey(rand.Reader) // 每次handshake都要，这里是dh 交换

	serverHello := &ServerHello{}
	rand.Read(serverHello.ServerRandom[:])
	serverHello.KeySharePub = sPriv.PublicKey().Bytes() // server端dh的发给客户端公钥

	transcriptHash := ComputeTranscriptHash(*clientHello, *serverHello)         // 摘要
	certVerifySig, _ := ecdsa.SignASN1(rand.Reader, serverPriv, transcriptHash) // 证书签名
	WriteJSON(conn, ServerFlight{Hello: *serverHello, CertDER: certDER, CertVerifySig: certVerifySig})

	sharedSecret, err := sPriv.ECDH(cPub) // shared secret
	if err != nil {
		return nil, err
	}
	sk, err := DeriveSessionKeys(sharedSecret, transcriptHash) // 共享密码，双方的write key iv都一样
	if err != nil {
		return nil, err
	}
	return &MiniTLSConn{
		conn:     conn,
		writeKey: sk.ServerWriteKey,
		writeIV:  sk.ServerWriteIV,
		readKey:  sk.ClientWriteKey,
		readIV:   sk.ClientWriteIV,
		Keys:     sk,
	}, nil
}

// ClientHandshake 在 conn 上执行 Mini-TLS 1.3 客户端 1-RTT 握手（含证书链校验与 CertificateVerify 验签），
// 返回已就绪的加密连接。
//
// 验收命令：go test -race -v ./crypto/step08_minitls -run TestMiniTLSHandshakeAndRecord
func ClientHandshake(conn net.Conn, serverName string, rootCA *x509.Certificate) (*MiniTLSConn, error) {
	// TODO (Step 8.4)
	cPriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	cHello := &ClientHello{}
	rand.Read(cHello.ClientRandom[:])
	cHello.ServerName = serverName
	cHello.KeySharePub = cPriv.PublicKey().Bytes() // ecdh 发公钥
	err := WriteJSON(conn, cHello)
	if err != nil {
		return nil, err
	}
	serverFlight := &ServerFlight{}
	err = ReadJSON(conn, serverFlight)
	if err != nil {
		return nil, err
	}
	cert, err := VerifyServerCert(serverFlight.CertDER, rootCA, serverName)
	if err != nil {
		return nil, err
	}
	transcriptHash := ComputeTranscriptHash(*cHello, serverFlight.Hello)
	// ecdsa 证书是否本人
	if certSPub, ok := cert.PublicKey.(*ecdsa.PublicKey); ok {
		verified := ecdsa.VerifyASN1(certSPub, transcriptHash, serverFlight.CertVerifySig)
		if !verified {
			return nil, ErrCertVerifyFailed
		}
	} else {
		return nil, errors.New("Unsupport cert sign")
	}
	sPub, _ := ecdh.X25519().NewPublicKey(serverFlight.Hello.KeySharePub) // ecdh 收server公钥
	sharedSecret, err := cPriv.ECDH(sPub)                                 // 算共享秘密
	if err != nil {
		return nil, err
	}
	sk, err := DeriveSessionKeys(sharedSecret, transcriptHash) // 共享密码，双方的write key iv都一样
	if err != nil {
		return nil, err
	}
	return &MiniTLSConn{
		conn:     conn,
		writeKey: sk.ClientWriteKey,
		writeIV:  sk.ClientWriteIV,
		readKey:  sk.ServerWriteKey,
		readIV:   sk.ServerWriteIV,
		Keys:     sk,
	}, nil
}

// SendRecord 使用本端 writeKey + RecordNonce(writeIV, writeSeq) 通过 AES-128-GCM 加密 plaintext 并写出，随后 writeSeq++。
//
// 验收命令：go test -race -v ./crypto/step08_minitls -run TestMiniTLSHandshakeAndRecord
func (c *MiniTLSConn) SendRecord(plaintext []byte) error {
	// TODO (Step 8.4)
	nonce := RecordNonce(c.writeIV, c.writeSeq)
	cipher, err := step04_aead.SealAESGCM(c.writeKey, nonce, plaintext, nil)
	if err != nil {
		return err
	}
	err = WriteFrame(c.conn, cipher)
	if err != nil {
		return err
	}
	c.writeSeq += 1
	return nil
}

// RecvRecord 读取一帧密文，使用本端 readKey + RecordNonce(readIV, readSeq) 通过 AES-128-GCM 解密校验，随后 readSeq++。
//
// 验收命令：go test -race -v ./crypto/step08_minitls -run TestMiniTLSHandshakeAndRecord
func (c *MiniTLSConn) RecvRecord() ([]byte, error) {
	// TODO (Step 8.4)
	nonce := RecordNonce(c.readIV, c.readSeq)
	sealed, err := ReadFrame(c.conn)
	if err != nil {
		return nil, err
	}
	plain, err := step04_aead.OpenAESGCM(c.readKey, nonce, sealed, nil)
	if err != nil {
		return nil, err
	}
	c.readSeq += 1
	return plain, nil
}
