package process

import (
	"encoding/json"
	"log/slog"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
)

type AckProcess struct {
	UserId   int
	UserName string
}

// 用来处理回执信息的
func (ap *AckProcess) ServeAckMes(mes *message.Message) {
	var ackmes message.SmsAckMes
	err := json.Unmarshal([]byte(mes.Data), &ackmes)
	if err != nil {
		slog.Warn("反序列化回执失败", "user_id", ap.UserId, "err", err)
		return
	}

	//安全校验
	if ap.UserId == 0 {
		slog.Warn("未登录连接发送回执", "to_user_id", ackmes.ToUserId, "msg_id", ackmes.MessageId)
		return
	}

	toup, err := userMgr.GetOnlineUserById(ackmes.ToUserId)
	if err != nil {
		// 回执要送给原发送者，人已经掉线时这条就是无处可送，属于正常情况
		slog.Debug("回执目标已下线", "user_id", ap.UserId, "to_user_id", ackmes.ToUserId, "msg_id", ackmes.MessageId)
		return
	}

	tf := utils.Transfer{
		Conn: toup.Conn,
	}
	data := ap.creatAckTrsMes(ackmes, toup)
	err = tf.WritePkg(data)
	if err != nil {
		// 原发送者可能刚好断开，回执送不出去属于常态
		slog.Debug("转发回执失败", "user_id", ap.UserId, "to_user_id", ackmes.ToUserId, "msg_id", ackmes.MessageId, "err", err)
		return
	}
}

func (ap *AckProcess) creatAckTrsMes(ackmes message.SmsAckMes, toup *UserProcess) []byte {
	acktfsmes := message.SmsAckTrsMes{
		FromUserId:   ap.UserId,
		FromUserName: ap.UserName,

		ToUserId:   toup.UserId,
		ToUserName: toup.UserName,

		MessageId: ackmes.MessageId,
	}

	data, err := utils.BuildPkg(message.SmsAckTrsMesType, acktfsmes)
	if err != nil {
		slog.Error("序列化回执失败", "user_id", ap.UserId, "to_user_id", toup.UserId, "msg_id", ackmes.MessageId, "err", err)
		return nil
	}
	return data
}
