package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
	"github.com/gomodule/redigo/redis"
	"golang.org/x/crypto/bcrypt"
)

type vUserResult struct {
	loginDur    time.Duration
	readCount   int64 //总读信息数
	pongCount   int64 //pong信息数
	stateCount  int64 //上下线状态通知信息
	gpCount     int64 //群发接收信息
	sendgpCount int64 //发送群聊信息的数量
	otherCount  int64 //其他信息数

	err error
}

const (
	idle = 0
	gp   = 1
)

func main() {
	var n int
	var seed, clean, runtest bool
	var modeName string
	var mode int
	var interval time.Duration
	flag.IntVar(&n, "n", 100, "用户数量")
	flag.BoolVar(&seed, "seed", false, "只造数据，造完退出")
	flag.BoolVar(&clean, "clean", false, "删除压测用户")
	flag.BoolVar(&runtest, "runtest", false, "测试完整流程")
	flag.StringVar(&modeName, "mode", "idle", "测试模式选择,idle只测心跳,gp测试群聊")
	flag.DurationVar(&interval, "interval", 5*time.Second, "设置发送消息的频率")
	//idle只发心跳，不发信息0  gp群聊模式1
	flag.Parse()

	if n <= 0 || n > 100000 {
		fmt.Println("n 必须在 1..100000 之间")
		return
	}
	if seed && clean {
		fmt.Println("seed与clean不能同时进行")
		return
	}

	if interval <= 0 {
		fmt.Println("interval不能小于0")
		return
	}

	switch modeName {
	case "idle":
		mode = idle
	case "gp":
		mode = gp
	default:
		fmt.Printf("未知的 -mode：%q，只支持 idle 或 gp\n", modeName)
		return
	}

	//写入数据测试
	if seed {
		added, existed := 0, 0
		//连接redis
		redisconn, err := redis.Dial("tcp", "127.0.0.1:6379")
		if err != nil {
			fmt.Println("redis dial err=", err)
			return
		}
		defer redisconn.Close()

		//算哈希
		pwd := "123456"
		hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
		if err != nil {
			fmt.Println("gethash err=", err)
			return
		}

		//设置数据，并写入redis
		for i := 1; i <= n; i++ {
			id := 900000 + i
			data, err := json.Marshal(message.User{
				UserId:   id,
				UserPwd:  string(hash),
				UserName: "load" + strconv.Itoa(id),
			})
			if err != nil {
				fmt.Println("marshal user err=", err)
				continue
			}

			//got 1 成功写进去了
			//got 0 数据库本来就有，没动
			got, err := redis.Int(redisconn.Do("hsetnx", "users", id, string(data)))
			if err != nil {
				fmt.Printf("redis hsetnx %d err=%v\n", id, err)
				return
			}
			if got == 1 {
				added++
			} else {
				existed++
			}
		}
		fmt.Printf("压测用户就绪：新增 %d 个 / 已存在 %d 个\n", added, existed)
		return
	}

	//清理数据以及离线数据库
	if clean {
		deleted, absent := 0, 0
		//连接redis
		redisconn, err := redis.Dial("tcp", "127.0.0.1:6379")
		if err != nil {
			fmt.Println("redis dial err=", err)
			return
		}
		defer redisconn.Close()

		//删用户，删离线消息表
		for i := 1; i <= n; i++ {
			id := 900000 + i
			got, err := redis.Int(redisconn.Do("hdel", "users", id))
			if err != nil {
				fmt.Printf("hdel %d err=%v\n", id, err)
				return
			}

			key := fmt.Sprintf("offlines:%d", id)
			_, err = redisconn.Do("del", key)
			if err != nil {
				fmt.Printf("del %s err=%v\n", key, err)
				return
			}

			if got == 1 {
				deleted++
			} else {
				absent++
			}
		}
		fmt.Printf("清理完成：删除 %d 个 / 扑空 %d 个\n", deleted, absent)
		return
	}

	//压测完整流程
	if runtest {
		dur := 30 * time.Second
		results := make([]vUserResult, n)
		var wg sync.WaitGroup

		start := time.Now()
		for i := 0; i < n; i++ {
			//错峰起跳：把 n 个客户端摊平在一个发送周期里（第 i 个等 i/n 个周期）。
			//不错峰的话，所有人同一瞬间发消息，服务端会撞上一次“惊群”式的假高峰，
			//测出来的 p95 是那一瞬间的排队，不是平均能力。idle 模式不需要，保持原样。
			var delay time.Duration
			if mode == gp {
				delay = interval * time.Duration(i) / time.Duration(n)
			}

			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				results[i] = runVuser(mode, 900001+i, "123456", dur, delay, interval)
			}(i)
		}
		wg.Wait()

		report(results, dur, time.Since(start), interval)
	}

}

// 对测试结果进行整理与统计：成功/失败数、登录耗时分位数、四类消息合计、吞吐。
// 只打印汇总，不逐人打印——客户端上百时逐人输出会把真正的结论淹没。
func report(results []vUserResult, window, elapsed, interval time.Duration) {
	succeeded, failed := 0, 0
	var pong, state, gp, other, readSum, sentSum int64
	lats := make([]time.Duration, 0, len(results))

	for _, r := range results {
		if r.err != nil {
			failed++
			continue // 出错的客户端整条跳过，否则它的 0 值会被当成一个“耗时 0”的样本
		}
		succeeded++
		lats = append(lats, r.loginDur)
		readSum += r.readCount
		pong += r.pongCount
		state += r.stateCount
		gp += r.gpCount
		other += r.otherCount
		sentSum += r.sendgpCount
	}

	fmt.Println()
	fmt.Println("=== 压测结果 ===")
	fmt.Printf("客户端 %d | 测试窗口 %v | 测试频率 %v ms | 实际耗时 %v | 成功 %d / 失败 %d\n",
		len(results), window, msOf(interval), elapsed.Round(time.Millisecond), succeeded, failed)

	printLatency("登录耗时", lats)

	total := pong + state + gp + other
	fmt.Printf("收到消息：Pong %d | 上下线通知 %d | 群聊 %d | 其他 %d（合计 %d）\n",
		pong, state, gp, other, total)

	// 校验：四类之和必须等于各客户端自己数到的总条数。
	// 对不上说明收包协程的 switch 漏了某种消息类型，有消息被算进了“其他”或干脆没记。
	if total != readSum {
		fmt.Printf("！校验失败：分类合计 %d ≠ 各客户端收到的总数 %d，检查收包协程的 switch\n", total, readSum)
	} else {
		fmt.Printf("校验：四类合计 = 收到总数 = %d\n", total)
	}

	// 群聊验算：一条群聊消息会被服务端转发给所有在线用户，
	// 所以“收到的群聊条数 ÷ 发出的群聊条数”应该约等于在线人数。
	// 明显偏小 → 有消息在服务端丢了或被漏分类；明显偏大 → 有人被重复计数。
	if sentSum > 0 {
		fmt.Printf("群聊验算：发出 %d 条 | 收到 %d 条 | 比值 %.1f（理论 ≈ 在线人数 %d）\n",
			sentSum, gp, float64(gp)/float64(sentSum), succeeded)
	} else {
		fmt.Println("群聊验算：没有发出群聊消息（idle 模式，或 gp 的发送全部失败）")
	}

	if secs := elapsed.Seconds(); secs > 0 {
		fmt.Printf("吞吐：收到 %.1f 条/秒 | 群聊 %.1f 条/秒\n",
			float64(total)/secs, float64(gp)/secs)
	}

	// 失败原因按“种类”归并，按次数从多到少排序后再打印前 5 种。
	// 顺序不能省：Go 的 map 遍历顺序是随机的，直接取前 5 个等于随机扔 5 种，
	// 完全可能把次数最多的那种扔掉。
	if failed > 0 {
		reasons := make(map[string]int, failed)
		for _, r := range results {
			if r.err != nil {
				reasons[r.err.Error()]++
			}
		}

		// 拍平成切片，才能排序
		type reasonStat struct {
			msg   string
			count int
		}
		list := make([]reasonStat, 0, len(reasons))
		for msg, cnt := range reasons {
			list = append(list, reasonStat{msg: msg, count: cnt})
		}
		// 次数多的排前面
		sort.Slice(list, func(i, j int) bool {
			return list[i].count > list[j].count
		})

		fmt.Printf("失败原因（共 %d 种）：\n", len(list))
		shown := 5
		if len(list) < shown {
			shown = len(list)
		}
		for i := 0; i < shown; i++ {
			fmt.Printf("  %4d 次  %s\n", list[i].count, list[i].msg)
		}
		if rest := list[shown:]; len(rest) > 0 {
			restCount := 0
			for _, r := range rest {
				restCount += r.count
			}
			fmt.Printf("  …… 另有 %d 种，合计 %d 次\n", len(rest), restCount)
		}
	}
}

// printLatency 打印一组耗时的 min / p50 / p95 / p99 / max，单位毫秒。
func printLatency(label string, ds []time.Duration) {
	if len(ds) == 0 {
		fmt.Printf("%s：没有成功样本\n", label)
		return
	}

	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })

	// 基数用 len-1，保证 q=1.0 时正好落在最后一个样本上，不会越界
	pick := func(q float64) time.Duration {
		idx := int(float64(len(ds)-1) * q)
		return ds[idx]
	}

	fmt.Printf("%s(ms)：min %.1f | p50 %.1f | p95 %.1f | p99 %.1f | max %.1f | 样本 %d\n",
		label, msOf(ds[0]), msOf(pick(0.50)), msOf(pick(0.95)), msOf(pick(0.99)), msOf(ds[len(ds)-1]), len(ds))
}

// msOf 把 time.Duration 换成毫秒的浮点数，保留小数便于看差异
func msOf(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1000.0
}

// 完整的测试流程，登录->读包->定时10秒发心跳包->dur时间后结束
func runVuser(mode int, id int, pwd string, dur time.Duration, delay time.Duration, interval time.Duration) (res vUserResult) {
	//登录取连接,并记录时间
	begin := time.Now()
	conn, err := userlogin(id, pwd)
	res.loginDur = time.Since(begin)
	if err != nil {
		res.err = fmt.Errorf("登录失败: %w", err)
		return
	}
	defer conn.Close()

	rd := utils.Transfer{Conn: conn}
	wt := utils.Transfer{Conn: conn}

	//一直在读包记录
	var readCount int64 = 0
	var stateCount int64 = 0
	var pongCount int64 = 0
	var otherCount int64 = 0

	//群聊信息发送数量
	var sendgpMescount int64 = 0
	//群聊信息接收数量
	var receivegpMescount int64 = 0

	//读包协程
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			mes, err := rd.ReadPkg()
			if err != nil {
				return
			}
			readCount++

			switch mes.Type {
			case message.PongMesType:
				pongCount++
			case message.NotifyUserStatusMesType:
				stateCount++
			case message.SmsTransferMesType:
				receivegpMescount++
			default:
				otherCount++
			}

		}
	}()

	//先定窗口
	deadline := time.After(dur)

	//错峰：在第一个发送周期内错开时间发出自己的第一条群聊消息。
	//deadline 必须在前面就建好——否则等待的时间会被算进测试窗口，
	if delay > 0 {
		time.Sleep(delay)
	}

	//一直写包,每十秒发一个心跳包
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	//发送消息，5秒一个消息的发
	gpTicker := time.NewTicker(interval)
	defer gpTicker.Stop()

	//设置mode路由
	var gpchan <-chan time.Time
	switch mode {
	case idle:
	case gp:
		gpchan = gpTicker.C
	default:
		res.err = fmt.Errorf("未知的测试模式：%d", mode)
		return
	}

	for {
		select {
		case <-ticker.C:
			data, err := utils.BuildPkg(message.PingMesType, message.PingMes{
				Timestamp: time.Now().Unix(),
			})
			if err != nil {
				res.err = err
				return
			}
			if err = wt.WritePkg(data); err != nil {
				res.err = err
				return
			}
		case <-gpchan:
			context := fmt.Sprintf("id：%d 群聊测试消息序号：%d", id, sendgpMescount)

			gpmes := message.SmsGPMessage{
				UserId:     id,
				UserName:   "测试用户" + strconv.Itoa(id),
				UserStatus: message.UserOnline,
				Content:    context,

				MessageId: utils.CreatMesId(id),
			}

			data, err := utils.BuildPkg(message.SmsGPMessageType, gpmes)
			if err != nil {
				res.err = err
				return
			}
			if err := wt.WritePkg(data); err != nil {
				res.err = err
				return
			}

			sendgpMescount++

		case <-deadline:
			conn.Close()
			<-readerDone

			res.readCount = readCount
			res.pongCount = pongCount
			res.stateCount = stateCount
			res.gpCount = receivegpMescount
			res.sendgpCount = sendgpMescount
			res.otherCount = otherCount
			return
		}

	}

}

func userlogin(id int, pwd string) (conn net.Conn, err error) {
	conn, err = net.DialTimeout("tcp", "127.0.0.1:8899", 10*time.Second)
	if err != nil {
		return nil, err
	}

	var loginmes = message.LoginMes{
		UserId:  id,
		UserPwd: pwd,
	}
	data, err := utils.BuildPkg(message.LoginMesType, loginmes)
	if err != nil {
		conn.Close()
		return nil, err
	}

	tf := utils.Transfer{
		Conn:    conn,
		Timeout: 15 * time.Second,
	}

	err = tf.WritePkg(data)
	if err != nil {
		conn.Close()
		return nil, err
	}

	for {
		mes, err := tf.ReadPkg()
		if err != nil {
			conn.Close()
			return nil, err
		}

		if mes.Type != message.LoginResMesType {
			continue
		}

		var resmes message.LoginResMes
		err = json.Unmarshal([]byte(mes.Data), &resmes)
		if err != nil {
			conn.Close()
			return nil, err
		}

		if resmes.Code != 200 {
			conn.Close()
			return nil, fmt.Errorf("登录返回code：%d  %v", resmes.Code, resmes.Error)
		}

		return conn, nil

	}
}
