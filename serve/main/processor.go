package main

//中转路由功能

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
	"github.com/ah233332/TalkMesh/serve/process"
)

type Processor struct {
	Conn     net.Conn
	UserId   int
	UserName string
}

// 通过 mes.Type 判断业务类型，创建持有当前 Conn 的 UserProcess，并将登录消息交给 ServerProcessLogin 处理。
// 注册分支目前只保留接入位置，未知类型会输出提示；各业务处理返回的 err 会继续交给调用方处理。
func (pr *Processor) ServeProcessMes(mes *message.Message) (err error) {

	switch mes.Type {
	case message.LoginMesType: //登陆请求
		up := process.UserProcess{
			Conn: pr.Conn,
		}
		err = up.ServerProcessLogin(mes)
		if err != nil {
			slog.Error("登录处理失败", "err", err)
			return
		}

		//登录成功后给pr赋值
		pr.UserId = up.UserId
		pr.UserName = up.UserName
	case message.RegisterMesType: //注册请求
		up := process.UserProcess{
			Conn: pr.Conn,
		}
		err = up.ServerProcessRegister(mes)
		if err != nil {
			slog.Error("注册处理失败", "err", err)
			return
		}
	case message.SmsGPMessageType: //群聊广播请求
		sp := process.SmsProcess{
			UserId:   pr.UserId,
			UserName: pr.UserName,
		}
		err = sp.ServeGroupMes(mes)
		if err != nil {
			slog.Error("群聊处理失败", "user_id", pr.UserId, "err", err)
			return
		}
	case message.PingMesType: //心跳请求
		pp := process.PingProcess{
			Conn: pr.Conn,
		}

		err = pp.ServePing(mes)
		if err != nil {
			slog.Error("心跳处理失败", "user_id", pr.UserId, "err", err)
			return
		}
	case message.SmsToUserMesType: //私聊请求
		sp := process.SmsProcess{
			Conn:     pr.Conn,
			UserId:   pr.UserId,
			UserName: pr.UserName,
		}
		err = sp.ServeToUserMes(mes)
		if err != nil {
			slog.Error("私聊处理失败", "user_id", pr.UserId, "err", err)
			return
		}
	case message.SmsAckMesType: //回执信息处理
		ap := process.AckProcess{
			UserId:   pr.UserId,
			UserName: pr.UserName,
		}
		ap.ServeAckMes(mes)
	default:
		// 只记类型，不打 mes.Data：消息体里可能带明文密码等敏感内容
		slog.Warn("未知消息类型", "msg_type", mes.Type, "user_id", pr.UserId)
	}
	return
}

// 通过 utils.Transfer 循环读取客户端数据包，把解析得到的 mes 交给 ServeProcessMes 路由处理。
// 遇到 io.EOF 表示客户端退出，其他读取或处理错误也会记录并返回，同时 defer 关闭当前 Conn。
func (pr *Processor) processTCP() (err error) {
	//断开连接
	defer pr.Conn.Close()
	defer func() {
		//广播
		if pr.UserId != 0 {
			up := process.UserProcess{
				Conn:     pr.Conn,
				UserId:   pr.UserId,
				UserName: pr.UserName,
			}
			up.NotifyOtherOnlineUser(up.UserId, message.UserOffline, up.UserName)
		}
	}()
	//断线前把自己从在线列表中删除
	defer func() {
		if pr.UserId != 0 {
			process.DelOnlineUser(pr.UserId)
		}
	}()

	tf := utils.Transfer{
		Conn:    pr.Conn,
		Timeout: 30 * time.Second,
	}

	for {
		mes, err := tf.ReadPkg()
		if err != nil {
			if errors.Is(err, io.EOF) {
				slog.Info("客户端已断开", "user_id", pr.UserId)
				return err
			}
			// 非 EOF 的读失败（连接重置等）同样多半是客户端断开，用 Debug 避免刷屏
			slog.Debug("读取消息失败", "user_id", pr.UserId, "err", err)
			return err
		}

		err = pr.ServeProcessMes(&mes)
		if err != nil {
			slog.Error("消息处理失败", "user_id", pr.UserId, "err", err)
			return err
		}
	}

}
