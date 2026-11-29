package process

import (
	"sync"
	"sync/atomic"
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
			recordAttempt(ip)
		}
		if allowed(ip) {
			t.Fatalf("5次失败后应该拒绝")
		}
	})

	t.Run("5次失败后休眠刷新", func(t *testing.T) {
		ip := "3.3.3.3"
		for i := 0; i < 5; i++ {
			recordAttempt(ip)
		}
		time.Sleep(60 * time.Millisecond)
		if !allowed(ip) {
			t.Fatalf("失败后等待后应放行")
		}
	})

	t.Run("clear清理之后应该放行", func(t *testing.T) {
		ip := "4.4.4.4"
		for i := 0; i < 5; i++ {
			recordAttempt(ip)
		}
		clearFails(ip)
		if !allowed(ip) {
			t.Fatalf("clear后应该正常放行")
		}
	})
}

func TestTryRegister(t *testing.T) {
	t.Run("正常5次后应拒绝", func(t *testing.T) {
		key := getRegisterKey("5.5.5.5")
		for i := 0; i < 5; i++ {
			//五次内都正常放行
			if !tryRegister(key) {
				t.Fatalf("5次以内应该放行")
			}
		}

		if tryRegister(key) {
			t.Fatalf("5次以上应该拒绝")
		}
	})

	t.Run("测试并发注册情况", func(t *testing.T) {
		key := getRegisterKey("6.6.6.6")
		var ok int32 = 0
		var wg sync.WaitGroup

		for i := 0; i < 50; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()

				if tryRegister(key) {
					atomic.AddInt32(&ok, 1)
				}
			}()
		}
		wg.Wait()
		if ok != 5 {
			t.Fatalf("并发注册还是有问题")
		}
	})

}
