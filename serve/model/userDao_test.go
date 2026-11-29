package model

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/gomodule/redigo/redis"
	"golang.org/x/crypto/bcrypt"
)

// UserDao 测试直接依赖本机 Redis，用 15 号库和生产（0 号库）隔离，
// 这样 FLUSHDB 清场也伤不到真实用户数据。
const (
	testRedisAddr = "127.0.0.1:6379"
	testRedisDB   = 15
)

// 测试连接池只建一次，用例之间复用
var testPool *redis.Pool

// newTestPool 懒初始化测试连接池，并 PING 一次确认 Redis 可用；
// 本机没起 Redis 时跳过测试，而不是让 go test 变红。
func newTestPool(t *testing.T) *redis.Pool {
	t.Helper()

	if testPool == nil {
		testPool = &redis.Pool{
			MaxIdle:     10,
			MaxActive:   0,
			IdleTimeout: 300 * time.Second,
			Dial: func() (redis.Conn, error) {
				// 关键：隔离库号必须写在池的 Dial 里，DAO 拿到的每个连接才会进 15 号库
				return redis.Dial("tcp", testRedisAddr, redis.DialDatabase(testRedisDB))
			},
		}
	}

	conn := testPool.Get()
	defer conn.Close()

	// pool.Get() 在 Dial 失败时会返回“错误连接”，Do 会把底层错误抛出来
	if _, err := redis.String(conn.Do("PING")); err != nil {
		t.Skipf("本机 Redis 不可用，跳过 UserDao 测试：%v", err)
	}

	return testPool
}

// newTestDao 返回一个可用的 DAO，并清空 15 号库，保证每个测试从干净状态开始
func newTestDao(t *testing.T) *UserDao {
	t.Helper()

	pool := newTestPool(t)

	conn := pool.Get()
	defer conn.Close()
	if _, err := conn.Do("FLUSHDB"); err != nil {
		t.Fatalf("清空测试库失败：%v", err)
	}

	return NewUserDao(pool)
}

// seedUser 预置一个已注册用户，密码按真实流程走 bcrypt 哈希
func seedUser(t *testing.T, dao *UserDao, id int, userName, plainPwd string) {
	t.Helper()

	err := dao.Register(&message.User{
		UserId:     id,
		UserName:   userName,
		UserStatus: message.UserOnline,
	}, []byte(hashPwd(t, plainPwd)))
	if err != nil {
		t.Fatalf("预置用户 %d 失败：%v", id, err)
	}
}

// hashPwd 生成测试用的密码哈希，用最小 cost 避免测试变慢
func hashPwd(t *testing.T, plainPwd string) string {
	t.Helper()

	hash, err := bcrypt.GenerateFromPassword([]byte(plainPwd), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("生成 bcrypt 哈希失败：%v", err)
	}
	return string(hash)
}

// TestGetUserById 示范写法：一个子测试一个场景，断言错误和数据都要看
func TestGetUserById(t *testing.T) {
	dao := newTestDao(t)

	t.Run("用户不存在", func(t *testing.T) {
		conn := dao.Pool.Get()
		defer conn.Close()

		user, err := dao.GetUserById(conn, 900001)
		if err != ERROR_USER_NOTEXISTS {
			t.Fatalf("期望 ERROR_USER_NOTEXISTS，实际：%v", err)
		}
		if user != nil {
			t.Fatalf("用户不存在时应返回 nil，实际：%+v", user)
		}
	})

	t.Run("用户存在", func(t *testing.T) {
		seedUser(t, dao, 900002, "测试用户", "abc123")

		conn := dao.Pool.Get()
		defer conn.Close()

		user, err := dao.GetUserById(conn, 900002)
		if err != nil {
			t.Fatalf("查询用户失败：%v", err)
		}
		if user.UserId != 900002 || user.UserName != "测试用户" {
			t.Fatalf("用户信息不符：%+v", user)
		}
		if user.UserPwd == "" {
			t.Fatal("UserPwd 不应为空")
		}
	})
}

// TestLogin 覆盖：密码正确 / 密码错误 / 用户不存在
func TestLogin(t *testing.T) {
	dao := newTestDao(t)
	//事先存入一个测试账户
	seedUser(t, dao, 123456, "测试", "123456")

	t.Run("密码正确", func(t *testing.T) {
		user, err := dao.Login(123456, "123456")
		if err != nil {
			t.Fatalf("密码正确应该成功登录")
		}
		if user == nil || user.UserName != "测试" {
			t.Fatalf("返回用户不符：%+v", user)
		}
	})

	t.Run("密码错误", func(t *testing.T) {
		_, err := dao.Login(123456, "111111")
		if err != ERROR_USER_PWD {
			t.Fatalf("期望 ERROR_USER_PWD，实际：%v", err)
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		_, err := dao.Login(111111, "111111")
		if err != ERROR_USER_NOTEXISTS {
			t.Fatalf("期望 ERROR_USER_NOTEXISTS，实际：%v", err)
		}
	})

}

// TestRegister 覆盖：正常注册 / 重复注册（原密码不被覆盖）/ 注册后能登录 / 并发同 id 只成功一个
func TestRegister(t *testing.T) {
	dao := newTestDao(t)

	t.Run("正常注册,且能正常登录", func(t *testing.T) {
		hashpwd := hashPwd(t, "abc123")
		err := dao.Register(&message.User{
			UserId:   111111,
			UserName: "测试1",
		}, []byte(hashpwd))
		if err != nil {
			t.Fatalf("正常注册应该成功")
		}

		user, err := dao.Login(111111, "abc123")
		if err != nil {
			t.Fatalf("密码正确应该成功登录")
		}
		if user == nil || user.UserName != "测试1" {
			t.Fatalf("返回用户不符：%+v", user)
		}
	})

	t.Run("重复注册", func(t *testing.T) {
		hashpwd := hashPwd(t, "abc123")
		err := dao.Register(&message.User{
			UserId:   222222,
			UserName: "测试2",
		}, []byte(hashpwd))
		if err != nil {
			t.Fatalf("正常第一次注册应该成功")
		}

		newPwd := hashPwd(t, "123456")
		err = dao.Register(&message.User{
			UserId:   222222,
			UserName: "测试2",
		}, []byte(newPwd))
		if err != ERROR_USER_EXISTS {
			t.Fatalf("期望 ERROR_USER_EXISTS，实际：%v", err)
		}

		user, err := dao.Login(222222, "abc123")
		if err != nil || user.UserName != "测试2" {
			t.Fatalf("重复注册拒绝后，登录首次信息应该成功")
		}
	})

	//并发同id只成功一个
	t.Run("并发注册测试", func(t *testing.T) {
		var wg sync.WaitGroup
		var counts int32
		var exists int32
		pwd := hashPwd(t, "114514")

		for i := 0; i < 50; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				user := message.User{
					UserId:   333333,
					UserName: "测试3",
				}

				err := dao.Register(&user, []byte(pwd))
				if err == nil {
					atomic.AddInt32(&counts, 1)
				}
				if err == ERROR_USER_EXISTS {
					atomic.AddInt32(&exists, 1)
				}
			}()
		}
		wg.Wait()
		if counts != 1 || exists != 49 {
			t.Fatalf("并发注册同一id应只允许一个成功")
		}

	})
}
