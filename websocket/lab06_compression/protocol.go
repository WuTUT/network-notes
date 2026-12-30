package lab06_compression

import (
	"compress/flate"
	"errors"
	"fmt"
	"strings"

	"network-labs/websocket/lab01_framing"
)

const (
	// ExtensionName 是 RFC 7692 §7 定义的官方 WebSocket 压缩扩展名称。
	ExtensionName = "permessage-deflate"

	// DefaultMaxDecompressedSize 是解压炸弹（Zip Bomb）的默认上限（1 MiB）。
	DefaultMaxDecompressedSize int64 = 1 << 20
)

// FlateTail 是 RFC 7692 §7.2.1 规定在发送前必须剥离、解压前必须补回的 4 字节 SYNC_FLUSH 尾标记。
var FlateTail = [4]byte{0x00, 0x00, 0xFF, 0xFF}

// DeflateParams 表示一次 RFC 7692 §7.1 permessage-deflate 扩展协商参数集。
type DeflateParams struct {
	ServerNoContextTakeover bool
	ClientNoContextTakeover bool
	// ServerMaxWindowBits 与 ClientMaxWindowBits 为 0 表示未指定（使用默认 15）；
	// 若显式指定，合法范围为 8..15。
	ServerMaxWindowBits int
	ClientMaxWindowBits int
}

// CompressConfig 配置压缩编解码器的角色、压缩级别与防解压炸弹上限。
type CompressConfig struct {
	Role                lab01_framing.Role
	Params              DeflateParams
	CompressionLevel    int   // 参考 compress/flate 常量，0 时使用 flate.DefaultCompression
	MaxDecompressedSize int64 // <= 0 时使用 DefaultMaxDecompressedSize
}

// 哨兵错误集合。
var (
	ErrNotImplemented         = errors.New("lab06_compression: not implemented")
	ErrInvalidExtensionHeader = errors.New("lab06_compression: invalid Sec-WebSocket-Extensions header")
	ErrDecompressedTooLarge   = errors.New("lab06_compression: decompressed payload exceeds limit (zip bomb defense)")
	ErrInvalidCompressedData  = errors.New("lab06_compression: invalid deflate stream")
	ErrControlFrameCompressed = errors.New("lab06_compression: control frames must not be compressed (RSV1=1)")
)

// DefaultCompressionLevel 返回合法的默认压缩级别常量，供实现参考。
func DefaultCompressionLevel(level int) int {
	if level == 0 {
		return flate.DefaultCompression
	}
	return level
}

// FormatExtensionHeader 是一个参考辅助函数：将协商结果序列化为规范的 Sec-WebSocket-Extensions 头值。
func FormatExtensionHeader(p DeflateParams) string {
	parts := []string{ExtensionName}
	if p.ServerNoContextTakeover {
		parts = append(parts, "server_no_context_takeover")
	}
	if p.ClientNoContextTakeover {
		parts = append(parts, "client_no_context_takeover")
	}
	if p.ServerMaxWindowBits > 0 {
		parts = append(parts, fmt.Sprintf("server_max_window_bits=%d", p.ServerMaxWindowBits))
	}
	if p.ClientMaxWindowBits > 0 {
		parts = append(parts, fmt.Sprintf("client_max_window_bits=%d", p.ClientMaxWindowBits))
	}
	return strings.Join(parts, "; ")
}
