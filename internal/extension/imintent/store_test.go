package imintent

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestNonKBAttemptConsumesOnRead(t *testing.T) {
	sid := "sess-consume-once"
	Record(sid, types.IntentGreeting)
	if !NonKBAttempt(sid) {
		t.Fatal("first NonKBAttempt should return true for greeting")
	}
	// 消费后再次调用必须返回 false，防止上一轮问候跨轮污染下一轮业务提问并绕过幻觉守卫。
	if NonKBAttempt(sid) {
		t.Fatal("second NonKBAttempt must return false after consumption")
	}
}
