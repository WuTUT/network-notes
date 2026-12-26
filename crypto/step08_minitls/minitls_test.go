package step08_minitls

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"net"
	"testing"
)

// TestCAAndServerCert 验收 Step 8.1 & 8.2：自建迷你 Root CA、签发服务端证书、以及域名/信任链校验。
// 运行命令：go test -v ./crypto/step08_minitls -run TestCAAndServerCert
func TestCAAndServerCert(t *testing.T) {
	rootCA, caKey, err := GenerateSelfSignedCA("Mini-Gateway Root CA")
	if err != nil {
		t.Fatalf("GenerateSelfSignedCA failed: %v", err)
	}
	if !rootCA.IsCA {
		t.Fatalf("rootCA.IsCA 应为 true")
	}

	certDER, _, err := IssueServerCert(rootCA, caKey, "bank.example.com")
	if err != nil {
		t.Fatalf("IssueServerCert failed: %v", err)
	}

	// 1. 合法证书 + 正确域名应验证通过
	cert, err := VerifyServerCert(certDER, rootCA, "bank.example.com")
	if err != nil {
		t.Fatalf("VerifyServerCert (valid) failed: %v", err)
	}
	if cert == nil {
		t.Fatalf("VerifyServerCert returned nil cert")
	}

	// 2. 域名不匹配应验证失败（防跨域名冒充）
	if _, err := VerifyServerCert(certDER, rootCA, "evil.example.com"); err == nil {
		t.Fatalf("域名不匹配时 VerifyServerCert 不应通过")
	}

	// 3. 陌生 CA 签发的证书应验证失败（防黑客自签证书）
	evilCA, evilKey, err := GenerateSelfSignedCA("Evil Untrusted CA")
	if err != nil {
		t.Fatal(err)
	}
	evilCertDER, _, err := IssueServerCert(evilCA, evilKey, "bank.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyServerCert(evilCertDER, rootCA, "bank.example.com"); err == nil {
		t.Fatalf("未受信任 CA 签发的证书不应通过 VerifyServerCert")
	}
}

// TestDeriveSessionKeys 验收 Step 8.3：双向独立会话密钥派生与握手摘要绑定。
// 运行命令：go test -v ./crypto/step08_minitls -run TestDeriveSessionKeys
func TestDeriveSessionKeys(t *testing.T) {
	shared := bytes.Repeat([]byte{0x42}, 32)
	th1 := bytes.Repeat([]byte{0x11}, 32)
	th2 := bytes.Repeat([]byte{0x22}, 32)

	k1, err := DeriveSessionKeys(shared, th1)
	if err != nil {
		t.Fatalf("DeriveSessionKeys failed: %v", err)
	}
	if len(k1.ClientWriteKey) != 16 || len(k1.ServerWriteKey) != 16 {
		t.Fatalf("WriteKey 长度应为 16 字节，got client=%d, server=%d", len(k1.ClientWriteKey), len(k1.ServerWriteKey))
	}
	if len(k1.ClientWriteIV) != 12 || len(k1.ServerWriteIV) != 12 {
		t.Fatalf("WriteIV 长度应为 12 字节，got client=%d, server=%d", len(k1.ClientWriteIV), len(k1.ServerWriteIV))
	}
	if bytes.Equal(k1.ClientWriteKey, k1.ServerWriteKey) {
		t.Fatalf("ClientWriteKey 与 ServerWriteKey 必须相互独立")
	}
	if bytes.Equal(k1.ClientWriteIV, k1.ServerWriteIV) {
		t.Fatalf("ClientWriteIV 与 ServerWriteIV 必须相互独立")
	}

	// 确定性验证
	k1Again, err := DeriveSessionKeys(shared, th1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(k1.ClientWriteKey, k1Again.ClientWriteKey) {
		t.Fatalf("相同输入应派生出完全一致的密钥")
	}

	// 握手摘要不同，派生密钥必须彻底变化
	k2, err := DeriveSessionKeys(shared, th2)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(k1.ClientWriteKey, k2.ClientWriteKey) {
		t.Fatalf("不同 transcriptHash 派生出的密钥不应相同")
	}
}

// TestMiniTLSHandshakeAndRecord 验收 Step 8.4：完整 1-RTT 握手、双向 AES-GCM 记录层通信与前向保密（PFS）验证。
// 运行命令：go test -race -v ./crypto/step08_minitls -run TestMiniTLSHandshakeAndRecord
func TestMiniTLSHandshakeAndRecord(t *testing.T) {
	rootCA, caKey, err := GenerateSelfSignedCA("Mini-Gateway Root CA")
	if err != nil {
		t.Fatal(err)
	}
	certDER, serverPriv, err := IssueServerCert(rootCA, caKey, "tls-fallback.example.com")
	if err != nil {
		t.Fatal(err)
	}

	runSession := func() *SessionKeys {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		srvErrCh := make(chan error, 1)
		var srvTLS *MiniTLSConn
		go func() {
			var err error
			srvTLS, err = ServerHandshake(sConn, certDER, serverPriv)
			if err != nil {
				srvErrCh <- err
				return
			}
			// 服务端收到客户端 2 条加密消息，各回一条加密响应
			for i := 0; i < 2; i++ {
				msg, err := srvTLS.RecvRecord()
				if err != nil {
					srvErrCh <- err
					return
				}
				reply := append([]byte("ECHO:"), msg...)
				if err := srvTLS.SendRecord(reply); err != nil {
					srvErrCh <- err
					return
				}
			}
			srvErrCh <- nil
		}()

		cliTLS, err := ClientHandshake(cConn, "tls-fallback.example.com", rootCA)
		if err != nil {
			t.Fatalf("ClientHandshake failed: %v", err)
		}

		for _, msg := range []string{"GET /secret HTTP/1.1", "second encrypted record"} {
			if err := cliTLS.SendRecord([]byte(msg)); err != nil {
				t.Fatalf("Client SendRecord failed: %v", err)
			}
			got, err := cliTLS.RecvRecord()
			if err != nil {
				t.Fatalf("Client RecvRecord failed: %v", err)
			}
			want := "ECHO:" + msg
			if string(got) != want {
				t.Fatalf("got %q, want %q", string(got), want)
			}
		}

		if err := <-srvErrCh; err != nil {
			t.Fatalf("Server side failed: %v", err)
		}
		if cliTLS.Keys == nil || srvTLS.Keys == nil {
			t.Fatalf("MiniTLSConn.Keys 应保存派生出的 SessionKeys")
		}
		if !bytes.Equal(cliTLS.Keys.ClientWriteKey, srvTLS.Keys.ClientWriteKey) {
			t.Fatalf("客户端与服务端派生密钥不一致")
		}
		return cliTLS.Keys
	}

	// 跑两次独立会话，验证前向保密（PFS）：即使使用同一张服务端证书，两次会话密钥也完全不同！
	keys1 := runSession()
	keys2 := runSession()
	if bytes.Equal(keys1.ClientWriteKey, keys2.ClientWriteKey) {
		t.Fatalf("两次独立握手派生出了相同的会话密钥，缺少前向保密（PFS）！")
	}
	t.Logf("[Mini-TLS 1.3 握手与双向加密通信成功] 会话1密钥=%x... vs 会话2密钥=%x... (PFS 验证通过)",
		keys1.ClientWriteKey[:6], keys2.ClientWriteKey[:6])
}

// TestMiniTLSMITMBlocked 验收 Step 8.4：模拟主动中间人 Eve 在握手途中掉包 X25519 公钥，
// 验证客户端能够通过 CertificateVerify 当场识破并中止连接！
// 运行命令：go test -race -v ./crypto/step08_minitls -run TestMiniTLSMITMBlocked
func TestMiniTLSMITMBlocked(t *testing.T) {
	rootCA, caKey, err := GenerateSelfSignedCA("Mini-Gateway Root CA")
	if err != nil {
		t.Fatal(err)
	}
	certDER, serverPriv, err := IssueServerCert(rootCA, caKey, "tls-fallback.example.com")
	if err != nil {
		t.Fatal(err)
	}

	// 构造 Client <──> Eve (MITM) <──> Server 三方内存管道
	cliSide, eveToCli := net.Pipe()
	eveToSrv, srvSide := net.Pipe()
	defer cliSide.Close()
	defer eveToCli.Close()
	defer eveToSrv.Close()
	defer srvSide.Close()

	// 服务端正常跑握手
	go func() {
		_, _ = ServerHandshake(srvSide, certDER, serverPriv)
	}()

	// 中间人 Eve：原样转发 ClientHello，但在 ServerFlight 回传途中把服务端的 X25519 公钥偷换成自己的！
	go func() {
		var ch ClientHello
		if err := ReadJSON(eveToCli, &ch); err != nil {
			return
		}
		if err := WriteJSON(eveToSrv, ch); err != nil {
			return
		}

		var flight ServerFlight
		if err := ReadJSON(eveToSrv, &flight); err != nil {
			return
		}
		// Eve 生成自己的 X25519 公钥并替换 ServerHello.KeySharePub！
		evePriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
		flight.Hello.KeySharePub = evePriv.PublicKey().Bytes()

		_ = WriteJSON(eveToCli, flight)
	}()

	// 客户端执行握手：由于 Eve 无法伪造服务端长期私钥对篡改后 TranscriptHash 的签名，必须当场报错！
	_, err = ClientHandshake(cliSide, "tls-fallback.example.com", rootCA)
	if err == nil {
		t.Fatalf("遭遇 MITM 偷换 X25519 公钥时，ClientHandshake 竟然通过了！")
	}
	if !errors.Is(err, ErrCertVerifyFailed) {
		t.Fatalf("期望返回 ErrCertVerifyFailed，实际得到: %v", err)
	}
	t.Logf("[MITM 拦截成功] Eve 偷换 X25519 公钥，被客户端 CertificateVerify 当场抓获: %v", err)
}
