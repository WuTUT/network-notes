package lab06_compression

import (
	"strconv"
	"strings"
)

// ParseExtensionOffers 解析 HTTP 握手中的 Sec-WebSocket-Extensions 头值，
// 提取所有合法的 permessage-deflate 候选参数集（忽略其他未知扩展；参数格式非法时返回 ErrInvalidExtensionHeader）。
func ParseExtensionOffers(headerVal string) ([]DeflateParams, error) {
	return parseExtensionList(headerVal)
}

func parseWindowBits(s string) (int, error) {
	switch s {
	case "8", "9", "10", "11", "12", "13", "14", "15":
		return strconv.Atoi(s)
	default:
		return 0, ErrInvalidExtensionHeader
	}
}

func applyDeflateParam(params *DeflateParams, key, val string, hasVal bool) error {
	switch key {
	case "server_no_context_takeover":
		if hasVal {
			return ErrInvalidExtensionHeader
		}
		params.ServerNoContextTakeover = true
	case "client_no_context_takeover":
		if hasVal {
			return ErrInvalidExtensionHeader
		}
		params.ClientNoContextTakeover = true
	case "server_max_window_bits":
		if !hasVal {
			return ErrInvalidExtensionHeader
		}
		n, err := parseWindowBits(val)
		if err != nil {
			return err
		}
		params.ServerMaxWindowBits = n
	case "client_max_window_bits":
		if !hasVal {
			return nil
		}
		n, err := parseWindowBits(val)
		if err != nil {
			return err
		}
		params.ClientMaxWindowBits = n
	default:
		return ErrInvalidExtensionHeader
	}
	return nil
}

type extParser struct {
	s string
	i int
}

// --- 1. 原子原语（所有手写 Parser 通用）---

func (p *extParser) eof() bool { return p.i >= len(p.s) }

func (p *extParser) skipSpaces() {
	for !p.eof() && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
}

func (p *extParser) peek() byte {
	p.skipSpaces()
	if p.eof() {
		return 0
	}
	return p.s[p.i]
}

func (p *extParser) match(ch byte) bool {
	if p.peek() == ch {
		p.i++
		return true
	}
	return false
}

// --- 2. 积木函数（对应 token / quoted-string）---

func isDelim(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == ',' || ch == ';' || ch == '=' || ch == '"'
}

func (p *extParser) readToken() string {
	p.skipSpaces()
	start := p.i
	for !p.eof() && !isDelim(p.s[p.i]) {
		p.i++
	}
	return p.s[start:p.i]
}

func (p *extParser) readQuoted() (string, error) {
	if !p.match('"') {
		return "", ErrInvalidExtensionHeader
	}
	var out strings.Builder
	for !p.eof() {
		ch := p.s[p.i]
		p.i++
		if ch == '\\' {
			if p.eof() {
				return "", ErrInvalidExtensionHeader
			}
			out.WriteByte(p.s[p.i])
			p.i++
			continue
		}
		if ch == '"' {
			return out.String(), nil
		}
		out.WriteByte(ch)
	}
	return "", ErrInvalidExtensionHeader // 未闭合引号
}

// value = token / quoted-string
func (p *extParser) readValue() (string, error) {
	if p.peek() == '"' {
		return p.readQuoted()
	}
	return p.readToken(), nil
}

// --- 3. 上层语法（直译 RFC 6455 §9.1 ABNF）---

// extension-list = 1#extension
func parseExtensionList(raw string) ([]DeflateParams, error) {
	p := &extParser{s: raw}
	p.skipSpaces()
	if p.eof() {
		return nil, nil
	}

	var offers []DeflateParams
	for {
		params, ok, err := p.parseExtension()
		if err != nil {
			return nil, err
		}
		if ok {
			offers = append(offers, params)
		}
		if !p.match(',') {
			break
		}
	}
	p.skipSpaces()
	if !p.eof() {
		return nil, ErrInvalidExtensionHeader // 尾巴有多余字符（如 "12"junk / a"12"）
	}
	return offers, nil
}

// extension = extension-token *( ";" extension-param )
// extension-param = token [ "=" ( token / quoted-string ) ]
func (p *extParser) parseExtension() (DeflateParams, bool, error) {
	name := strings.ToLower(p.readToken())
	if name == "" {
		return DeflateParams{}, false, ErrInvalidExtensionHeader
	}

	isDeflate := name == ExtensionName
	var params DeflateParams
	seen := make(map[string]bool)

	for p.match(';') {
		key := strings.ToLower(p.readToken())
		if key == "" {
			return DeflateParams{}, false, ErrInvalidExtensionHeader // 拦住 "; ;" 与尾部分号
		}
		hasVal := p.match('=')
		var val string
		if hasVal {
			var err error
			if val, err = p.readValue(); err != nil || val == "" {
				return DeflateParams{}, false, ErrInvalidExtensionHeader // 拦住未闭合引号 / "key="
			}
		}
		if !isDeflate {
			continue // 未知扩展：只完成词法推进，不校验业务参数
		}
		if seen[key] {
			return DeflateParams{}, false, ErrInvalidExtensionHeader
		}
		seen[key] = true
		if err := applyDeflateParam(&params, key, val, hasVal); err != nil {
			return DeflateParams{}, false, err
		}
	}
	return params, isDeflate, nil
}

// NegotiateDeflate 从客户端提交的候选列表与服务端偏好中选出最终生效的 permessage-deflate 参数。
// 若无可用候选返回 (DeflateParams{}, false)。
func NegotiateDeflate(clientOffers []DeflateParams, serverPref DeflateParams) (DeflateParams, bool) {
	if len(clientOffers) == 0 {
		return DeflateParams{}, false
	}
	chosen := clientOffers[0]
	if serverPref.ServerNoContextTakeover {
		chosen.ServerNoContextTakeover = true
	}
	if serverPref.ClientNoContextTakeover {
		chosen.ClientNoContextTakeover = true
	}
	if serverPref.ServerMaxWindowBits > 0 && (chosen.ServerMaxWindowBits == 0 || serverPref.ServerMaxWindowBits < chosen.ServerMaxWindowBits) {
		chosen.ServerMaxWindowBits = serverPref.ServerMaxWindowBits
	}
	if serverPref.ClientMaxWindowBits > 0 && (chosen.ClientMaxWindowBits == 0 || serverPref.ClientMaxWindowBits < chosen.ClientMaxWindowBits) {
		chosen.ClientMaxWindowBits = serverPref.ClientMaxWindowBits
	}
	return chosen, true
}
