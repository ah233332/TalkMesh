package process

import (
	"encoding/json"
	"log/slog"
	"net"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
)

type PingProcess struct {
	Conn net.Conn
}

// 接收处理客户端发送的pingMes心跳，并返回pongMes信息
func (pp *PingProcess) ServePing(mes *message.Message) error {
	var pingMes message.PingMes

	err := json.Unmarshal([]byte(mes.Data), &pingMes)
	if err != nil {
		slog.Warn("反序列化心跳请求失败", "err", err)
		return err
	}
	var pongMes message.PongMes
	pongMes.Timestamp = pingMes.Timestamp

	data, err := utils.BuildPkg(message.PongMesType, pongMes)
	if err != nil {
		slog.Error("序列化心跳响应失败", "err", err)
		return err
	}
	//此时data就是可直接发送的pongMes

	tf := utils.Transfer{
		Conn: pp.Conn,
	}
	err = tf.WritePkg(data)
	if err != nil {
		// 心跳写失败通常意味着连接已经坏了，属于断线常态，交给上层断开处理
		slog.Debug("发送心跳响应失败", "addr", pp.Conn.RemoteAddr().String(), "err", err)
		return err
	}

	return nil
}
