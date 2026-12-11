package process

//处理有关客户的信息功能

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
	"github.com/ah233332/TalkMesh/serve/model"
	"github.com/gomodule/redigo/redis"
	"golang.org/x/crypto/bcrypt"
)

type UserProcess struct {
	Conn     net.Conn
	UserId   int
	UserName string
}

const (
	onlinelistNumber = 50 //在线名单切块人数
)

// 通过 json.Unmarshal 将 mes.Data 还原为 LoginMes，取出 UserId 和 UserPwd，并调用 MyUserDao.Login 查询 Redis。
// 根据返回的 user 和 err 填充 LoginResMes.Code 与 Error，区分登录成功、密码错误、用户不存在和未知错误。
// 最后将 LoginResMes 序列化到外层 Message.Data，并通过 Transfer.WritePkg 把处理结果返回客户端。
func (up *UserProcess) ServerProcessLogin(mes *message.Message) (err error) {
	//1.先从mes中取出mes data,并直接反序列化成LoginMes
	var loginmes message.LoginMes
	err = json.Unmarshal([]byte(mes.Data), &loginmes)
	if err != nil {
		slog.Error("反序列化登录请求失败", "err", err)
		return
	}

	var loginResMesData message.LoginResMes

	//取出网页端或者up.conn的ip地址
	ip := loginmes.ClientIP
	if ip == "" && up.Conn != nil {
		ip = utils.IPFromAddr(up.Conn.RemoteAddr().String())
	}

	//按照ip判断登录是否过于频繁
	if !allowed(ip) {
		//不允许连续登录
		loginResMesData.Code = 429
		loginResMesData.Error = "登录过于频繁"
		err = sendLoginResMes(up.Conn, loginResMesData)
		if err != nil {
			slog.Error("发送登录响应失败", "user_id", loginmes.UserId, "ip", ip, "err", err)
			return
		}
	} else {
		//需要到redis数据库去验证登录
		user, err := model.MyUserDao.Login(loginmes.UserId, loginmes.UserPwd)

		if err != nil {
			//校验失败
			switch err {
			case model.ERROR_USER_PWD:
				loginResMesData.Code = 403 //密码错误
				loginResMesData.Error = err.Error()
				//记录同一ip登录失败次数
				recordAttempt(ip)
			case model.ERROR_USER_NOTEXISTS:
				loginResMesData.Code = 500 //用户不存在
				loginResMesData.Error = err.Error()
				//记录同一ip登录失败次数
				recordAttempt(ip)
			default:
				loginResMesData.Code = 505 //未知错误
				loginResMesData.Error = "未定义的错误"
			}
			slog.Warn("登录失败", "user_id", loginmes.UserId, "ip", ip, "code", loginResMesData.Code, "reason", loginResMesData.Error)

			err = sendLoginResMes(up.Conn, loginResMesData)
			if err != nil {
				slog.Error("发送登录响应失败", "user_id", loginmes.UserId, "ip", ip, "err", err)
				return err
			}
		} else {
			//校验成功
			loginResMesData.Code = 200 //登录成功
			slog.Info("登录成功", "user_id", user.UserId, "user_name", user.UserName, "ip", ip)

			//0.清空同一ip登录失败记录
			clearFails(ip)

			//1.登陆成功后的用户放入userMgr中
			up.UserId = user.UserId
			up.UserName = user.UserName
			userMgr.AddOnlineUser(up)

			//2.把自己上线的信息发送给其他人
			up.NotifyOtherOnlineUser(loginmes.UserId, message.UserOnline, up.UserName)

			//3.把当前在线用户，全都放入loginResMes.UsersId
			//遍历UserMgr.onlineUsers的副本
			onlinelist := userMgr.Snapshot()
			//分页发送在线表
			allpage := (len(onlinelist) + onlinelistNumber - 1) / onlinelistNumber //向上取整
			loginResMesData.Allpage = allpage
			for i := 0; i < allpage; i++ {
				loginResMesData.Page = i + 1
				loginResMesData.Users = nil
				list := onlinelist[onlinelistNumber*i : min(onlinelistNumber*(i+1), len(onlinelist))]
				for _, up := range list {
					loginResMesData.Users = append(loginResMesData.Users, message.User{
						UserId:     up.UserId,
						UserName:   up.UserName,
						UserStatus: message.UserOnline,
					})
				}
				//4.发送登录响应信息
				err = sendLoginResMes(up.Conn, loginResMesData)
				if err != nil {
					slog.Error("发送登录响应失败", "user_id", loginmes.UserId, "ip", ip, "page", loginResMesData.Page, "err", err)
					return err
				}
			}

			//5.处理离线消息
			//登录成功时，才推送离线消息
			if loginResMesData.Code == 200 {
				up.RangeOffLines()
			}
		}
	}

	return

}

// sendLoginResMes 只负责把一份登录响应写到连接上。
// 失败不在函数内部记日志：调用方手里有 user_id 和 ip，由它记一条即可，避免同一个错误打两遍。
func sendLoginResMes(conn net.Conn, resmes message.LoginResMes) (err error) {
	//声明返回信息,并赋值
	data, err := utils.BuildPkg(message.LoginResMesType, resmes)
	if err != nil {
		return
	}
	//此时data就是要发送出的内容

	tf := &utils.Transfer{
		Conn: conn,
	}
	//发送data返回到客户端
	err = tf.WritePkg(data)
	if err != nil {
		return
	}

	return
}

func (up *UserProcess) ServerProcessRegister(mes *message.Message) (err error) {
	//1.把mes数据反序列化整出来
	var registerMes message.RegisterMes
	err = json.Unmarshal([]byte(mes.Data), &registerMes)
	if err != nil {
		slog.Error("反序列化注册请求失败", "err", err)
		return
	}

	//根据ip取出key
	ip := registerMes.ClientIP
	if ip == "" && up.Conn != nil {
		ip = utils.IPFromAddr(up.Conn.RemoteAddr().String())
	}
	key := getRegisterKey(ip)

	//2.设置好ResMes信息
	var registerResMes message.RegisterResMes
	if !tryRegister(key) {
		//不允许连续注册
		registerResMes.Code = 429
		registerResMes.Error = "注册过于频繁"

		err = sendRegisterResMes(up.Conn, registerResMes)
		if err != nil {
			slog.Error("发送注册响应失败", "user_id", registerMes.User.UserId, "ip", ip, "code", registerResMes.Code, "err", err)
			return err
		}
	} else {
		if registerMes.User.UserId <= 0 || registerMes.User.UserPwd == "" || registerMes.User.UserPwd == "0" || registerMes.User.UserName == "" ||
			len(registerMes.User.UserPwd) < 6 || len(registerMes.User.UserPwd) > 30 {
			registerResMes.Code = 401
			registerResMes.Error = "用户ID必须为正数，密码和用户名不能为空"

			err = sendRegisterResMes(up.Conn, registerResMes)
			if err != nil {
				slog.Error("发送注册响应失败", "user_id", registerMes.User.UserId, "ip", ip, "code", registerResMes.Code, "err", err)
				return
			}
		} else {
			//将密码进行哈希处理
			hashpwd, err := bcrypt.GenerateFromPassword([]byte(registerMes.User.UserPwd), bcrypt.DefaultCost)
			if err != nil {
				slog.Error("密码哈希失败", "user_id", registerMes.User.UserId, "err", err)
				registerResMes.Code = 505
				registerResMes.Error = err.Error()
			} else {
				err = model.MyUserDao.Register(&registerMes.User, hashpwd)
				switch err {
				case nil:
					registerResMes.Code = 200 //表示注册成功
					slog.Info("注册成功", "user_id", registerMes.User.UserId, "user_name", registerMes.User.UserName, "ip", ip)
				case model.ERROR_USER_EXISTS:
					registerResMes.Code = 400 //表示注册ID被占用
					registerResMes.Error = err.Error()
				default:
					registerResMes.Code = 505 //表示其他错误情况
					registerResMes.Error = "未定义的错误"
				}
			}

			err = sendRegisterResMes(up.Conn, registerResMes)
			if err != nil {
				slog.Error("发送注册响应失败", "user_id", registerMes.User.UserId, "ip", ip, "code", registerResMes.Code, "err", err)
				return err
			}
		}
	}
	return
}

// sendRegisterResMes 只负责把一份注册响应写到连接上。
// 失败不在函数内部记日志：调用方手里有 user_id 和 ip，由它记一条即可。
func sendRegisterResMes(conn net.Conn, resmes message.RegisterResMes) (err error) {
	//序列化返回的信息并发送到客户端
	data, err := utils.BuildPkg(message.RegisterResMesType, resmes)
	if err != nil {
		return
	}
	//此时data就是准备发送的内容

	tf := utils.Transfer{
		Conn: conn,
	}

	err = tf.WritePkg(data)
	if err != nil {
		return
	}
	return
}

// 用来处理离线消息的函数方法
func (up *UserProcess) RangeOffLines() {
	redisConn := model.MyUserDao.Pool.Get()
	defer redisConn.Close()

	key := fmt.Sprintf("offlines:%d", up.UserId)
	datas, err := redis.Strings(redisConn.Do("lrange", key, 0, -1))
	if err != nil {
		slog.Error("读取离线消息失败", "user_id", up.UserId, "err", err)
		return
	}

	if len(datas) == 0 {
		return
	}

	tf := utils.Transfer{
		Conn: up.Conn,
	}

	count := 0
	for _, data := range datas {
		err = tf.WritePkg([]byte(data))
		if err != nil {
			slog.Warn("补发离线消息失败", "user_id", up.UserId, "sent", count, "total", len(datas), "err", err)
			break
		}
		count++
	}

	if count == len(datas) {
		_, err = redisConn.Do("del", key)
		if err != nil {
			slog.Error("删除离线消息队列失败", "user_id", up.UserId, "err", err)
			return
		}
	}

}

// 通知所有在线用户的方法
// userId要通知其他的在线好友(目前无好友功能，即为全部用户)，通知状态信息
func (up *UserProcess) NotifyOtherOnlineUser(userId int, statue int, userName string) {
	//遍历onlineUsers,然后一个个发送NotifyUserStatusMes
	for _, up := range userMgr.Snapshot() {
		//先过滤自己
		if up.UserId == userId {
			continue
		}
		//开始通知，引出一个函数方法
		//u是自己的userprocess up是其他人的userprocess
		up.serverNotifyOther(userId, statue, userName)
	}
}

// 用来服务NotifyOtherOnlineUser的函数方法，
// 主要做了打包信息并发送的功能
func (up *UserProcess) serverNotifyOther(userId int, statue int, userName string) {
	data, err := up.creatNotifyMes(userId, statue, userName)
	if err != nil {
		slog.Error("组装上下线通知失败", "user_id", userId, "to_user_id", up.UserId, "err", err)
		return
	}
	//此时data就是可直接发送的信息
	//发送信息
	tf := utils.Transfer{
		Conn: up.Conn,
	}
	err = tf.WritePkg(data)
	if err != nil {
		slog.Warn("发送上下线通知失败", "user_id", userId, "to_user_id", up.UserId, "err", err)
		return
	}

}

// 用来服务serverNotifyOther的函数方法，
// 主要功能是打包通知其他人上线或下线等状态的信息，避免重复打包
func (up *UserProcess) creatNotifyMes(userId int, statue int, userName string) (data []byte, err error) {
	var notifyUserStatusMes message.NotifyUserStatusMes
	notifyUserStatusMes.UserId = userId
	notifyUserStatusMes.Status = statue
	notifyUserStatusMes.UserName = userName

	//将notifyUserStatusMes序列化
	data, err = utils.BuildPkg(message.NotifyUserStatusMesType, notifyUserStatusMes)
	if err != nil {
		slog.Error("序列化上下线通知失败", "user_id", userId, "err", err)
		return
	}
	return
}
