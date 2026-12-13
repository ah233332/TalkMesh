package main

//主要功能
//1.监听
//2.等待客户端的连接
//3.初始化的工作

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"github.com/ah233332/TalkMesh/common/logger"
	"github.com/ah233332/TalkMesh/serve/model"
	"github.com/ah233332/TalkMesh/serve/web"
)

type connTracker struct {
	connMu sync.Mutex
	conns  map[net.Conn]struct{}
}

func newConnTracker() *connTracker {
	return &connTracker{
		conns: make(map[net.Conn]struct{}),
	}
}

func (c *connTracker) add(conn net.Conn) {
	c.connMu.Lock()
	defer c.connMu.Unlock()

	c.conns[conn] = struct{}{}
}

func (c *connTracker) remove(conn net.Conn) {
	c.connMu.Lock()
	defer c.connMu.Unlock()

	delete(c.conns, conn)
}

func (c *connTracker) closeAll() {
	c.connMu.Lock()
	list := make([]net.Conn, 0, len(c.conns))
	for conn := range c.conns {
		list = append(list, conn)
	}
	c.connMu.Unlock()

	for _, v := range list {
		v.Close()
	}
}

// 通过全局 pool 调用 NewUserDao 创建用户数据访问对象，并赋值给 model.MyUserDao。
// 后续登录等业务可以直接复用该对象访问 Redis，无需重复创建连接池。
func initUserDao() {
	model.MyUserDao = model.NewUserDao(pool)
}

// 通过 initPool 和 initUserDao 初始化 Redis 相关依赖，再使用 net.Listen 监听 0.0.0.0:8899。
// 循环调用 Accept 接收 conn，为每个连接创建 Processor 并启动 goroutine 执行 processTCP，从而并发处理多个客户端。
func main() {
	//配置log日志
	logger.Init()
	//读取配置信息
	config := loadConfig()
	//初始化redis连接池
	initPool(config.RedisAddr, config.RedisMaxIdle, config.RedisMaxActive, config.RedisIdleTimeout)
	//初始化UserDao
	initUserDao()
	//初始化connTracker
	tracker := newConnTracker()
	var wg sync.WaitGroup

	//TCP监听
	slog.Info("服务器开始监听", "addr", config.TCPAddr)
	listen, err := net.Listen("tcp", config.TCPAddr)
	if err != nil {
		slog.Error("TCP 监听失败", "addr", config.TCPAddr, "err", err)
		return
	}
	defer listen.Close()

	//web监听与连接
	webServer, err := web.NewServer(config.WebAddr)
	if err != nil {
		slog.Error("web监听与连接启动失败", "webaddr", config.WebAddr, "err", err)
		return
	}
	go func() {
		err := webServer.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("web端服务退出失败", "webaddr", config.WebAddr, "err", err)
		}
	}()

	//这部分是监听退出信号，然后关闭listen.Accept()
	//syscall.sigterm是linux退出信号, Unix/POSIX 通用的
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		slog.Info("ctx(监听ctrl+c)收到退出通知,停止接收新连接")
		//关闭8899的TCP门
		listen.Close()
	}()

	//TCP连接
	for {
		conn, err := listen.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				break
			} else {
				slog.Error("listen accept err", "err", err)
				continue
			}
		}

		tracker.add(conn)
		wg.Add(1)

		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("连接处理panic", "panic", r, "stack", string(debug.Stack()))
				}
			}()
			defer wg.Done()
			defer tracker.remove(conn)

			pr := Processor{Conn: conn}
			pr.processTCP()
		}()
	}

	//这部分是5秒内shutdown轮询，计数清零 → 自己走，用来关闭webServer.ListenAndServe()
	shutdownctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	//关闭8900的http门
	err = webServer.Shutdown(shutdownctx)
	if err != nil {
		slog.Error("web端服务关闭超时", "err", err)
	}

	web.CloseAllSessions()
	tracker.closeAll()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		slog.Info("所有连接已优雅退出")
	case <-time.After(5 * time.Second):
		slog.Warn("等待超时，强制退出")
	}
}
