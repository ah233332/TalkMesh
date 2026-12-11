package process

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
	"github.com/ah233332/TalkMesh/serve/model"
)

type SmsProcess struct {
	Conn     net.Conn
	UserId   int
	UserName string
}

// 处理群聊消息的核心函数方法
func (sp *SmsProcess) ServeGroupMes(mes *message.Message) (err error) {
	//1.先把消息解出来
	var smsMes message.SmsGPMessage
	err = json.Unmarshal([]byte(mes.Data), &smsMes)
	if err != nil {
		slog.Warn("反序列化群聊消息失败", "user_id", sp.UserId, "err", err)
		return
	}

	//安全校验
	if sp.UserId == 0 {
		err = model.ERROR_USER_NOTLOGIN
		return
	}
	smsMes.UserId = sp.UserId
	smsMes.UserName = sp.UserName

	data, err := utils.BuildPkg(message.SmsTransferMesType, smsMes)
	if err != nil {
		slog.Error("序列化群聊消息失败", "user_id", sp.UserId, "err", err)
		return
	}

	for _, up := range userMgr.Snapshot() {

		errSend := sp.sendMes(up.Conn, data)
		if errSend != nil {
			slog.Warn("群聊投递失败", "from_user_id", sp.UserId, "to_user_id", up.UserId, "err", errSend)
			continue
		}
	}

	return
}

// 主要功能用来给在线用户发送信息。
func (sp *SmsProcess) sendMes(conn net.Conn, data []byte) (err error) {

	tf := utils.Transfer{
		Conn: conn,
	}
	err = tf.WritePkg(data)
	if err != nil {
		return
	}
	return
}

// 服务私聊的核心代码，转发信息+返回信息
func (sp *SmsProcess) ServeToUserMes(mes *message.Message) (err error) {
	var toUserMes message.SmsToUserMes
	err = json.Unmarshal([]byte(mes.Data), &toUserMes)
	if err != nil {
		slog.Warn("反序列化私聊消息失败", "user_id", sp.UserId, "err", err)
		return
	}

	//安全校验
	if sp.UserId == 0 { //是否登录
		err = model.ERROR_USER_NOTLOGIN
		err = sp.toUserResMes(err, toUserMes.MessageId)
		if err != nil {
			sp.logResFail(&toUserMes, err)
			return
		}
		return
	}
	if sp.UserId != toUserMes.UserId { //发送者信息是否一致
		err = model.ERROR_USER_MISMATCH
		err = sp.toUserResMes(err, toUserMes.MessageId)
		if err != nil {
			sp.logResFail(&toUserMes, err)
			return
		}
		return
	}
	if toUserMes.ToUserId == sp.UserId { //判断发送者是否为自己
		err = model.ERROR_SEND_USER
		err = sp.toUserResMes(err, toUserMes.MessageId)
		if err != nil {
			sp.logResFail(&toUserMes, err)
			return
		}
		return
	}

	// 查redis是否存在目标用户
	redisConn := model.MyUserDao.Pool.Get()
	defer redisConn.Close()

	_, redisErr := model.MyUserDao.GetUserById(redisConn, toUserMes.ToUserId)
	if redisErr != nil {
		if redisErr != model.ERROR_USER_NOTEXISTS {
			err = model.ERROR_SERVE_REDIS
			err = sp.toUserResMes(err, toUserMes.MessageId)
			if err != nil {
				sp.logResFail(&toUserMes, err)
				return
			}
			return
		} else {
			err = redisErr
			err = sp.toUserResMes(err, toUserMes.MessageId)
			if err != nil {
				sp.logResFail(&toUserMes, err)
				return
			}
			return
		}
	}

	//查询目标用户是否在线
	up, err := userMgr.GetOnlineUserById(toUserMes.ToUserId)
	toUserMes.UserName = sp.UserName
	if err != nil {
		//目标用户不在线的情况
		//调用离线函数
		err = sp.transferOffMes(&toUserMes)
		if err != nil {
			//发送离线消息失败
			slog.Error("离线消息保存失败", "user_id", sp.UserId, "to_user_id", toUserMes.ToUserId, "msg_id", toUserMes.MessageId, "err", err)
			err = sp.toUserResMes(err, toUserMes.MessageId)
			if err != nil {
				sp.logResFail(&toUserMes, err)
				return
			}
			return
		} else {
			//成功发送离线消息
			err = sp.toUserResMes(model.SUS_SEND_OFFLINE, toUserMes.MessageId)
			if err != nil {
				sp.logResFail(&toUserMes, err)
				return
			}
			return
		}

	} else {
		//目标用户在线的情况下
		//调用转发函数
		err = sp.transferToUserMes(&toUserMes, up)
		if err != nil {
			//转发信息失败
			slog.Warn("私聊转发失败", "user_id", sp.UserId, "to_user_id", toUserMes.ToUserId, "msg_id", toUserMes.MessageId, "err", err)
			err = sp.toUserResMes(err, toUserMes.MessageId)
			if err != nil {
				sp.logResFail(&toUserMes, err)
				return
			}
			return
		} else {
			//成功转发信息
			err = sp.toUserResMes(err, toUserMes.MessageId)
			if err != nil {
				sp.logResFail(&toUserMes, err)
				return
			}
			return
		}
	}

}

// 服务端转发私信的函数方法。
// 失败不在这里记日志：调用方在转发失败的分支里记一条，并带上 msg_id。
func (sp *SmsProcess) transferToUserMes(toUserMes *message.SmsToUserMes, up *UserProcess) (err error) {

	data, err := utils.BuildPkg(message.SmsToUserTransferMesType, toUserMes)
	if err != nil {
		return err
	}

	tf := utils.Transfer{
		Conn: up.Conn,
	}
	err = tf.WritePkg(data)
	if err != nil {
		return
	}
	return
}

// 服务端返回客户端的响应信息
func (sp *SmsProcess) toUserResMes(err error, messageID string) error {
	//封装返回客户端的信息
	var toUserResMes message.SmsToUserResMes
	if err != nil {
		switch err {
		case model.ERROR_USER_NOTONLINE:
			toUserResMes.Code = 400 //目标用户不在线
			toUserResMes.Error = err.Error()
		case model.SUS_SEND_OFFLINE:
			toUserResMes.Code = 201 //成功发送离线消息
			toUserResMes.Error = err.Error()
		case model.ERROR_USER_NOTLOGIN:
			toUserResMes.Code = 401 //用户未登录
			toUserResMes.Error = err.Error()
		case model.ERROR_SEND_USER:
			toUserResMes.Code = 402 //发送对象错误
			toUserResMes.Error = err.Error()
		case model.ERROR_USER_MISMATCH:
			toUserResMes.Code = 403 //发送者身份不一致
			toUserResMes.Error = err.Error()
		case model.ERROR_USER_NOTEXISTS:
			toUserResMes.Code = 405 //目标用户不存在
			toUserResMes.Error = err.Error()

		default:
			toUserResMes.Code = 505 //未知错误
			toUserResMes.Error = err.Error()
		}
	} else {
		toUserResMes.Code = 200 //发送成功
	}

	toUserResMes.MessageId = messageID

	data, err := utils.BuildPkg(message.SmsToUserResMesType, toUserResMes)
	if err != nil {
		return err
	}
	//此时data为可直接返回的信息

	tf := utils.Transfer{
		Conn: sp.Conn,
	}
	err = tf.WritePkg(data)
	if err != nil {
		return err
	}
	return err
}

// logResFail 统一记录「发送私聊响应失败」。
// 私聊响应在内层函数里构造并写出，出错时统一从这里记一条，避免每个调用分支各写一遍。
func (sp *SmsProcess) logResFail(toUserMes *message.SmsToUserMes, err error) {
	slog.Error("发送私聊响应失败", "user_id", sp.UserId, "to_user_id", toUserMes.ToUserId, "msg_id", toUserMes.MessageId, "err", err)
}

// 离线消息处理方法
func (sp *SmsProcess) transferOffMes(toUserMes *message.SmsToUserMes) (err error) {
	// !这里可以加入离线消息功能
	//默认已登录 发送对象不是自己 发送者身份一致 目标用户不在线 目标用户存在redis

	//1.从连接池取一根链接
	redisConn := model.MyUserDao.Pool.Get()
	defer redisConn.Close()

	//2.存入redis list
	data, err := utils.BuildPkg(message.SmsToUserTransferMesType, toUserMes)
	if err != nil {
		return
	}

	key := fmt.Sprintf("offlines:%d", toUserMes.ToUserId)
	value := string(data)

	_, err = redisConn.Do("rpush", key, value)
	if err != nil {
		return
	}

	//加上限，最多100条离线信息
	_, err = redisConn.Do("ltrim", key, -100, -1)
	if err != nil {
		return
	}

	return
}
