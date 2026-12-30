package lab05_streaming

// UTF8Validator 是基于确定性有限自动机（DFA）的增量 UTF-8 校验器，
// 支持跨分片逐字节校验与首字节非法即 Fail-Fast。
type UTF8Validator struct {
	state uint8
}

// NewUTF8Validator 创建一个处于接受态的增量 UTF-8 校验器。
func NewUTF8Validator() *UTF8Validator {
	return &UTF8Validator{}
}

// Feed 向自动机喂入一段字节流；一旦遇到非法 UTF-8 字节立即进入拒绝态并返回 false（Fail-Fast）。
// 若当前处于合法的多字节字符中间态，仍返回 true（需在消息结束时调 Valid() 确认未截断）。
func (v *UTF8Validator) Feed(p []byte) bool {
	for _, b := range p {
		v.state = UTF8StateTable[v.state+UTF8ClassTable[b]]
		if v.state == UTF8Reject {
			return false
		}
	}
	return true
}

// Valid 判断当前自动机是否停留在完整接受态（用于 FIN=1 时检测截断的多字节字符）。
func (v *UTF8Validator) Valid() bool {
	return v.state == UTF8Accept
}

// Reset 将自动机重置回初始接受态，便于复用。
func (v *UTF8Validator) Reset() {
	v.state = 0
}
