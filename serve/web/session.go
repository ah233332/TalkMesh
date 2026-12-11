package web

import (
	//安全随机数
	"crypto/rand"

	//hex 十六进制与字节之间的转换
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
)

// 每个会话最多保留的消息条数
const maxMsgs = 200

type storeMsg struct {
	Meg message.Message
	At  time.Time
}

type Session struct {
	Conn     net.Conn
	UserId   int
	UserName string
	//浏览器http与tcp连接读取时间不一致,需要预存信息
	Msgs []storeMsg
	mu   sync.Mutex

	Users map[int]*message.User //用户在线表

	Pending  map[string]*pendingMes //等待回执信息
	Reported map[string]bool        //标记是否打印响应信息

	Seen     map[string]bool //记录信息，用来去重
	Seenlist []string        //标记顺序，用来删去重表
}

type pendingMes struct {
	Data   []byte
	SentAt time.Time
	Count  int
}

var (
	sessMu   sync.RWMutex
	sessions = make(map[string]*Session)
)

func (ss *Session) addPending(mesId string, data []byte) {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	ss.Pending[mesId] = &pendingMes{
		Data:   data,
		SentAt: time.Now(),
		Count:  0,
	}
}

func (ss *Session) removePending(mesId string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	delete(ss.Pending, mesId)
}

func (ss *Session) snapshotIDs() []string {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	var list []string
	for i := range ss.Pending {
		list = append(list, i)
	}
	return list
}

const (
	notExist   = 1 //不存在
	maxout     = 2 //超过最大重发数
	timenotout = 3 //没超时
	timeout    = 4 //超时
)

func (ss *Session) takePending(mesId string, maxCount int, maxTime time.Duration) ([]byte, bool, int) {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	var state int
	//判断id是否存在待办
	pendingMes, ok := ss.Pending[mesId]
	if !ok {
		state = notExist
		return nil, false, state
	}

	//判断是否超过最大重发数
	if pendingMes.Count >= maxCount {
		state = maxout
		return nil, false, state
	}

	//判断是否超时(超过3s为超时)
	//还没到 3 秒 → return nil, false（不重发）；
	//超过 3 秒 → 继续往下走，计数、重发
	if time.Since(pendingMes.SentAt) < maxTime {
		//没超时不重发
		state = timenotout
		return nil, false, state
	}

	pendingMes.Count++
	pendingMes.SentAt = time.Now()
	data := append([]byte(nil), pendingMes.Data...)
	//超时重发
	state = timeout
	return data, true, state

}

func (ss *Session) markReported(mesId string) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	if ss.Reported[mesId] {
		return false
	}

	ss.Reported[mesId] = true
	return true
}

func (ss *Session) delReported(mesId string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	delete(ss.Reported, mesId)
}

func addSession(sid string, s *Session) {
	sessMu.Lock()
	defer sessMu.Unlock()

	sessions[sid] = s

}

func getSession(sid string) (*Session, bool) {
	sessMu.RLock()
	defer sessMu.RUnlock()

	sess, ok := sessions[sid]
	return sess, ok
}

// 删除会话
func delSession(sid string) {
	sessMu.Lock()
	s, ok := sessions[sid]
	delete(sessions, sid)
	sessMu.Unlock()

	if ok {
		s.Conn.Close()
	}

}

// 关闭所有网页会话：锁里只拷一份 sid 清单，锁外逐个删除（关连接在 delSession 里做）
func CloseAllSessions() {
	sessMu.Lock()
	var list = make([]string, 0, len(sessions))
	for sid := range sessions {
		list = append(list, sid)
	}
	sessMu.Unlock()

	for _, v := range list {
		delSession(v)
	}
}

// 生成一个随机sessionID,给cookie充当用户身份验证
func newSessionID() string {
	b := make([]byte, 16)
	//把随机数塞满b
	_, err := rand.Read(b)
	if err != nil {
		return ""
	}
	//cookie只收文本，随机[]byte有可能包含空格、特殊符号等,需要转码

	//十六进制处理后成字符串
	//hex只是其中一种编码方式，还有base64 base32等等
	//hex是文本编码中最省事的一种
	return hex.EncodeToString(b)

}

// 浏览器的心跳保活
// web.go->serve
func (ss *Session) sendping() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		data, err := buildpingMes()
		if err != nil {
			slog.Error("组装心跳请求失败", "user_id", ss.UserId, "err", err)
			return
		}

		tf := utils.Transfer{
			Conn: ss.Conn,
		}

		err = tf.WritePkg(data)
		if err != nil {
			// 网页会话连的那条 TCP 断了，属于常态
			slog.Debug("网页心跳写失败", "user_id", ss.UserId, "err", err)
			return
		}
	}

}

// 组装pingmes信息
func buildpingMes() (data []byte, err error) {
	var pingmes message.PingMes
	pingmes.Timestamp = time.Now().UnixMilli()

	data, err = utils.BuildPkg(message.PingMesType, pingmes)
	if err != nil {
		slog.Error("序列化心跳请求失败", "err", err)
		return nil, err
	}

	return data, err

}

// 持续监听ackMes 进行重发信息
func (ss *Session) retryAckMes() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	tf := utils.Transfer{
		Conn: ss.Conn,
	}
	for range ticker.C {
		for _, v := range ss.snapshotIDs() {
			data, ok, state := ss.takePending(v, 3, 3*time.Second)

			if !ok {
				//不在待办列表、超时、超次数,就直接删除
				switch state {
				case notExist:
				case maxout:
					ss.removePending(v)
					ss.delReported(v)
					slog.Warn("私聊重发 3 次仍未确认，已放弃", "user_id", ss.UserId, "msg_id", v)
				case timenotout:
				default:
					slog.Warn("重发检查出现未知状态", "user_id", ss.UserId, "msg_id", v)
				}
			} else if ok && state == timeout {
				//进行重发信息
				err := tf.WritePkg(data)
				if err != nil {
					slog.Debug("网页重发私聊失败", "user_id", ss.UserId, "msg_id", v, "err", err)
					ss.removePending(v)
					ss.delReported(v)
					return
				}
			}
		}
	}

}

// 读服务端发送的信息，并存入Msgs
func (ss *Session) readloop() {
	tf := utils.Transfer{
		Conn:    ss.Conn,
		Timeout: 30 * time.Second,
	}

	for {
		show := true //默认存进Msgs

		mes, err := tf.ReadPkg()
		if err != nil {
			// 浏览器关页面、连接超时都会走到这里，属于常态
			slog.Debug("网页会话读取失败", "user_id", ss.UserId, "err", err)
			return
		}

		//跳过心跳的返回信息
		if mes.Type == message.PongMesType {
			continue
		}

		//收到服务器转发的私聊时，发送回执信息
		if mes.Type == message.SmsToUserTransferMesType {
			var toUsermes message.SmsToUserTransferMes

			err := json.Unmarshal([]byte(mes.Data), &toUsermes)
			if err != nil {
				slog.Warn("解析转发的私聊失败", "user_id", ss.UserId, "err", err)
				continue
			}

			var mesId = toUsermes.MessageId //取出消息ID
			//加锁查去重表
			ss.mu.Lock()
			ok := ss.Seen[mesId]
			if ok {
				//存在说明打印输出过了，不重复打印
				ss.mu.Unlock()
				show = false
				//发送ACK回执信息
				err = sendAckMes(toUsermes, ss.UserId, ss.UserName, ss.Conn)
				if err != nil {
					slog.Warn("发送私聊回执失败", "user_id", ss.UserId, "msg_id", mesId, "err", err)
				}

			} else {
				//不存在则登记去重表，打印内容
				ss.Seen[mesId] = true
				ss.Seenlist = append(ss.Seenlist, mesId)

				//删除旧的消息内容
				if len(ss.Seenlist) > maxseen {
					oldest := ss.Seenlist[0]
					ss.Seenlist = ss.Seenlist[1:]
					delete(ss.Seen, oldest)
				}

				//防止内存占用越滚越多
				if cap(ss.Seenlist) > 2*len(ss.Seenlist) {
					// 底层数组浪费超过一半，压一次
					compact := make([]string, len(ss.Seenlist))
					copy(compact, ss.Seenlist)
					ss.Seenlist = compact
				}

				ss.mu.Unlock()

				//发送ACK回执信息
				err = sendAckMes(toUsermes, ss.UserId, ss.UserName, ss.Conn)
				if err != nil {
					slog.Warn("发送私聊回执失败", "user_id", ss.UserId, "msg_id", mesId, "err", err)
				}
			}
		}

		//收到私聊响应信息时
		if mes.Type == message.SmsToUserResMesType {
			var res message.SmsToUserResMes
			if err := json.Unmarshal([]byte(mes.Data), &res); err == nil {
				if res.Code != 200 {
					ss.removePending(res.MessageId)
					ss.delReported(res.MessageId)
				} else if !ss.markReported(res.MessageId) {
					show = false // 第二次及以后的 200，不显示
				}
			}
		}

		//收到回执信息时
		if mes.Type == message.SmsAckTrsMesType {
			var ack message.SmsAckTrsMes
			if err := json.Unmarshal([]byte(mes.Data), &ack); err == nil {
				ss.removePending(ack.MessageId)
				ss.delReported(ack.MessageId)
			}
		}

		//更新在线表
		var online *message.User
		var offlineId int
		if mes.Type == message.NotifyUserStatusMesType {
			var m message.NotifyUserStatusMes
			if err := json.Unmarshal([]byte(mes.Data), &m); err != nil {
				continue
			}

			//在线增加
			if m.Status == message.UserOnline {
				online = &message.User{
					UserId:     m.UserId,
					UserName:   m.UserName,
					UserStatus: m.Status,
				}
			} else { //离线清除
				offlineId = m.UserId
			}

		}

		ss.mu.Lock()

		if online != nil { //增加在线
			ss.Users[online.UserId] = online
		} else if offlineId != 0 { //清理离线
			delete(ss.Users, offlineId)
		}

		//消息列表
		if show {
			ss.Msgs = append(ss.Msgs, storeMsg{
				Meg: mes,
				At:  time.Now(),
			})

			//只保留最近 maxMsgs 条，避免长时间挂机越积越多
			if len(ss.Msgs) > maxMsgs {
				ss.Msgs = ss.Msgs[len(ss.Msgs)-maxMsgs:]
			}

		}

		ss.mu.Unlock()

	}
}

// 用来发送私聊回执信息
func sendAckMes(ToUserTrsMes message.SmsToUserTransferMes, formId int, formName string, conn net.Conn) (err error) {
	//插入回执信息函数
	ackmes := message.SmsAckMes{
		FromUserId:   formId,
		FromUserName: formName,
		ToUserId:     ToUserTrsMes.UserId,
		ToUserName:   ToUserTrsMes.UserName,

		MessageId: ToUserTrsMes.MessageId,
	}

	data, err := utils.BuildPkg(message.SmsAckMesType, ackmes)
	if err != nil {
		slog.Error("序列化回执失败", "user_id", formId, "to_user_id", ToUserTrsMes.UserId, "msg_id", ToUserTrsMes.MessageId, "err", err)
		return nil
	}

	tf := utils.Transfer{
		Conn: conn,
	}
	err = tf.WritePkg(data)
	if err != nil {
		slog.Debug("发送回执写失败", "user_id", formId, "to_user_id", ToUserTrsMes.UserId, "msg_id", ToUserTrsMes.MessageId, "err", err)
		return
	}
	return
}

// 复制一份消息列表
func (ss *Session) snapshot() []storeMsg {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	list := make([]storeMsg, len(ss.Msgs))
	copy(list, ss.Msgs)
	return list
}

// 复制一份在线用户列表
func (ss *Session) snapshotUsers() []message.User {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	list := make([]message.User, 0, len(ss.Users))

	for _, v := range ss.Users {
		list = append(list, *v)
	}

	return list
}
