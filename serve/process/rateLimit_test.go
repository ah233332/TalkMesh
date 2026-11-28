package process

import (
	"testing"
	"time"
)

func TestRateLimit(t *testing.T) {
	old := rateWindow
	rateWindow = 50 * time.Millisecond
	defer func() { rateWindow = old }()

	t.Run("未记录ip正常放行", func(t *testing.T) {
		ip := "1.1.1.1"
		if !allowed(ip) {
			t.Fatalf("未记录的ip应该正常放行")
		}
	})

	t.Run("5次失败后应拒绝", func(t *testing.T) {
		ip := "2.2.2.2"
		for i := 0; i < 5; i++ {
			recordFail(ip)
		}
		if allowed(ip) {
			t.Fatalf("5次失败后应该拒绝")
		}
	})

	t.Run("5次失败后休眠刷新", func(t *testing.T) {
		ip := "3.3.3.3"
		for i := 0; i < 5; i++ {
			recordFail(ip)
		}
		time.Sleep(60 * time.Millisecond)
		if !allowed(ip) {
			t.Fatalf("失败后等待后应放行")
		}
	})

	t.Run("clear清理之后应该放行", func(t *testing.T) {
		ip := "4.4.4.4"
		for i := 0; i < 5; i++ {
			recordFail(ip)
		}
		clearFails(ip)
		if !allowed(ip) {
			t.Fatalf("clear后应该正常放行")
		}
	})
}
