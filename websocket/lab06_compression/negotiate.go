package lab06_compression

// ParseExtensionOffers 解析 HTTP 握手中的 Sec-WebSocket-Extensions 头值，
// 提取所有合法的 permessage-deflate 候选参数集（忽略其他未知扩展；参数格式非法时返回 ErrInvalidExtensionHeader）。
func ParseExtensionOffers(headerVal string) ([]DeflateParams, error) {
	return nil, ErrNotImplemented
}

// NegotiateDeflate 从客户端提交的候选列表与服务端偏好中选出最终生效的 permessage-deflate 参数。
// 若无可用候选返回 (DeflateParams{}, false)。
func NegotiateDeflate(clientOffers []DeflateParams, serverPref DeflateParams) (DeflateParams, bool) {
	panic(ErrNotImplemented)
}
