package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/ah233332/TalkMesh/common/message"
	"github.com/ah233332/TalkMesh/common/utils"
)

const maxseen = 1000

// 编译器指令
//
//go:embed static
var staticFS embed.FS

//相当于整了一个文件系统，里面包含这static目录下面所有文件内容
//把整个 static/ 文件夹压进 exe 里，并提供一个只读的 Open/ReadFile 接口

func NewServer(addr string) (*http.Server, error) {
	//静态文件：embed 的根是项目目录，切到 static/ 后按 /static/xxx 访问
	//sub相当于创建了一个新的文件系统视图，只能往子文件目录里面进
	//s.Sub(fsys, dir) 的语义是“把 dir 当成新的根目录”
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}

	//创建一个新的路由器
	mux := http.NewServeMux()
	//http.FS(sub) 就是转接头，把 fs.FS 适配成 http.FileSystem
	//http.FileServer 创建一个“按路径找文件并返回”的通用 handler
	//http.StripPrefix 请求进来先去掉 /static/ 前缀，再交给文件服务器
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(sub))))

	//handle 给"会处理请求的对象"
	//handlefunc 直接给"函数"

	//路径 函数
	//创建路由表单，设置路径与对应函数，把路径和函数绑在一起
	//这里的函数不是普通函数，是经过handlefunc包装过的函数，是handler接口值
	//匹配规则是最长前缀优先
	mux.HandleFunc("/", index)
	mux.HandleFunc("/login", login)
	mux.HandleFunc("/register", register)
	mux.HandleFunc("/chat", chat)
	mux.HandleFunc("/api/messages", apiMessages)
	mux.HandleFunc("/sendall", sendall)
	mux.HandleFunc("/sendone", sendone)
	mux.HandleFunc("/logout", logout)

	//只构造server,不启动
	server := &http.Server{Addr: addr, Handler: mux}
	return server, nil

	//listenandserve第二个变量如果是nil，代表使用全局默认路由器
	//可能会与第三方其他库撞车
	//好处是省事，坏处是全局共享
}

// w响应文本，把响应文本的组装封装成一个接口，把响应信息按http格式返回浏览器
// r请求文本，把浏览器的请求解析成一个结构体方法，可以在go中解析操作浏览器的请求文本
func index(w http.ResponseWriter, r *http.Request) {
	//从 embed 的文件系统里读一个文件，设好类型，返回给浏览器
	http.ServeFileFS(w, r, staticFS, "static/index.html")
}

// 登录
func login(w http.ResponseWriter, r *http.Request) {
	//0. 读浏览器的表单信息
	r.ParseForm()
	id, err := strconv.Atoi(r.FormValue("userId"))
	if err != nil {
		fmt.Fprint(w, "用户ID必须是数字")
		return
	}
	pwd := r.FormValue("userPwd")

	// 1. 连服务端
	conn, err := net.DialTimeout("tcp", "127.0.0.1:8899", 3*time.Second)
	if err != nil {
		fmt.Fprintf(w, "连接失败: %v", err)
		return
	}

	// 2. 组 LoginMes
	loginMes := message.LoginMes{
		UserId:  id,
		UserPwd: pwd,

		ClientIP: utils.IPFromAddr(r.RemoteAddr),
	}
	pkg, err := utils.BuildPkg(message.LoginMesType, loginMes)
	if err != nil {
		fmt.Fprintf(w, "序列化失败: %v", err)
		conn.Close()
		return
	}

	// 3. 发送并读响应（5 秒超时）
	tf := utils.Transfer{Conn: conn, Timeout: 5 * time.Second}
	if err := tf.WritePkg(pkg); err != nil {
		fmt.Fprintf(w, "发送失败: %v", err)
		conn.Close()
		return
	}

	resMes, err := tf.ReadPkg()
	if err != nil {
		fmt.Fprintf(w, "读取响应失败: %v", err)
		conn.Close()
		return
	}

	var res message.LoginResMes
	if err := json.Unmarshal([]byte(resMes.Data), &res); err != nil {
		fmt.Fprintf(w, "解析响应失败: %v", err)
		conn.Close()
		return
	}

	if res.Code == 429 {
		conn.Close()
		http.Error(w, "登录过于频繁，请稍后再试", http.StatusTooManyRequests)
		return
	}

	if res.Code != 200 {
		conn.Close() // 失败才关
		fmt.Fprintf(w, "登录失败: %s", res.Error)
		return
	}

	users := make(map[int]*message.User, len(res.Users))
	for i := range res.Users {
		u := res.Users[i]
		users[u.UserId] = &u
	}

	if res.Page != res.Allpage {
		for {
			rMes, err := tf.ReadPkg()
			if err != nil {
				fmt.Fprintf(w, "读取响应失败: %v", err)
				conn.Close()
				return
			}
			if rMes.Type != message.LoginResMesType {
				continue
			}
			var loginres message.LoginResMes
			if err := json.Unmarshal([]byte(rMes.Data), &loginres); err != nil {
				fmt.Fprintf(w, "解析响应失败: %v", err)
				conn.Close()
				return
			}

			for _, v := range loginres.Users {
				users[v.UserId] = &v
			}

			if loginres.Page == loginres.Allpage {
				break
			}
		}
	}

	userName := ""
	u, ok := users[id]
	if ok {
		userName = u.UserName
	}

	ss := &Session{
		Conn:     conn,
		UserId:   id,
		UserName: userName,

		Users:    users,
		Pending:  make(map[string]*pendingMes),
		Reported: make(map[string]bool),

		Seen:     make(map[string]bool),
		Seenlist: make([]string, 0, maxseen),
	}

	//登录成功
	//设置cookie专属的校验码
	//分别存到session表单与浏览器中
	sid := newSessionID()
	if sid == "" {
		conn.Close()
		fmt.Fprint(w, "生成会话失败")
		return
	}

	addSession(sid, ss)

	//开启读取服务端发送的信息
	go ss.readloop()

	//开启监听回执信息，重发
	go ss.retryAckMes()

	//开启心跳协程
	go ss.sendping()

	http.SetCookie(w, &http.Cookie{
		Name:     "sid",
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
	})
	//返回一个“请去这个地址”的响应,浏览器收到后自动再请求一次
	//它不执行目标页面的代码
	http.Redirect(w, r, "/chat", http.StatusSeeOther)
}

// 注册
func register(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		http.ServeFileFS(w, r, staticFS, "static/register.html")
		return
	}

	r.ParseForm()
	id, err := strconv.Atoi(r.FormValue("userId"))
	name := r.FormValue("userName")
	pwd := r.FormValue("userPwd")
	if err != nil || id <= 0 || name == "" || pwd == "" || len(pwd) < 6 || len(pwd) > 30 {
		fmt.Fprint(w, "用户ID必须是正整数，用户名和密码不能为空，<a href=\"/register\">返回</a>")
		return
	}

	conn, err := net.DialTimeout("tcp", "127.0.0.1:8899", 3*time.Second)
	if err != nil {
		fmt.Fprintf(w, "连接失败: %v", err)
		return
	}
	defer conn.Close()

	regMes := message.RegisterMes{
		User: message.User{
			UserId:   id,
			UserName: name,
			UserPwd:  pwd,
		},
		ClientIP: utils.IPFromAddr(r.RemoteAddr),
	}
	pkg, err := utils.BuildPkg(message.RegisterMesType, regMes)
	if err != nil {
		fmt.Fprintf(w, "序列化失败: %v", err)
		return
	}

	tf := utils.Transfer{Conn: conn, Timeout: 5 * time.Second}
	if err := tf.WritePkg(pkg); err != nil {
		fmt.Fprintf(w, "发送失败: %v", err)
		return
	}

	resMes, err := tf.ReadPkg()
	if err != nil {
		fmt.Fprintf(w, "读取响应失败: %v", err)
		return
	}

	var res message.RegisterResMes
	if err := json.Unmarshal([]byte(resMes.Data), &res); err != nil {
		fmt.Fprintf(w, "解析响应失败: %v", err)
		return
	}

	if res.Code == 429 {
		http.Error(w, "注册过于频繁，请稍后再试", http.StatusTooManyRequests)
		return
	}

	if res.Code != 200 {
		fmt.Fprintf(w, "注册失败: %s，<a href=\"/register\">返回</a>", res.Error)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// 聊天
func chat(w http.ResponseWriter, r *http.Request) {
	//获取cookie
	cookie, err := r.Cookie("sid")
	if err != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	//验证cookie
	if _, ok := getSession(cookie.Value); !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.ServeFileFS(w, r, staticFS, "static/chat.html")
}

// msgView 是给前端渲染用的消息结构
type msgView struct {
	Type     string `json:"type,omitempty"` // group / private / notify / result
	UserId   int    `json:"userId,omitempty"`
	UserName string `json:"userName,omitempty"`
	Content  string `json:"content,omitempty"`
	Text     string `json:"text,omitempty"`
	Time     string `json:"time"`
}

type messagesResp struct {
	Me       msgView   `json:"me"`
	Messages []msgView `json:"messages"`
	Users    []msgView `json:"users"`
}

// statusText 把私聊结果码翻译成中文
func statusText(code int) string {
	switch code {
	case 200:
		return "目标用户在线，发送成功"
	case 201:
		return "目标用户离线，成功发送离线消息"
	case 400:
		return "目标用户不在线"
	case 401:
		return "用户未登录"
	case 402:
		return "发送对象错误"
	case 403:
		return "发送者身份不一致"
	case 405:
		return "目标用户不存在"
	default:
		return "发送失败"
	}
}

// viewOf 把协议消息转换成前端好渲染的结构
func (ss *Session) viewOf(mes message.Message, at time.Time) (msgView, bool) {
	switch mes.Type {
	case message.SmsTransferMesType:
		//群聊信息
		var m message.SmsTransferMes
		if err := json.Unmarshal([]byte(mes.Data), &m); err != nil {
			return msgView{}, false
		}
		return msgView{Type: "group", UserId: m.UserId, UserName: m.UserName, Content: m.Content, Time: at.Format("15:04")}, true
	case message.SmsToUserTransferMesType:
		//私聊信息
		var m message.SmsToUserTransferMes
		if err := json.Unmarshal([]byte(mes.Data), &m); err != nil {
			return msgView{}, false
		}
		return msgView{Type: "private", UserId: m.UserId, UserName: m.UserName, Content: m.Content, Time: at.Format("15:04")}, true
	case message.NotifyUserStatusMesType:
		//状态变化信息
		var m message.NotifyUserStatusMes
		if err := json.Unmarshal([]byte(mes.Data), &m); err != nil {
			return msgView{}, false
		}
		text := "用户状态变化"
		switch m.Status {
		case message.UserOnline:
			text = "上线了"
		case message.UserOffline:
			text = "离线了"
		case message.UserBusyStatus:
			text = "忙碌"
		}
		return msgView{Type: "notify", UserId: m.UserId, UserName: m.UserName, Text: text, Time: at.Format("15:04")}, true
	case message.SmsToUserResMesType:
		//私聊响应信息
		var m message.SmsToUserResMes
		if err := json.Unmarshal([]byte(mes.Data), &m); err != nil {
			return msgView{}, false
		}
		return msgView{Type: "result", Text: statusText(m.Code), Time: at.Format("15:04")}, true
	case message.SmsAckTrsMesType:
		//私聊回执信息
		var m message.SmsAckTrsMes
		if err := json.Unmarshal([]byte(mes.Data), &m); err != nil {
			return msgView{}, false
		}
		return msgView{Type: "result", UserId: m.ToUserId, Text: fmt.Sprintf("%s(%d) 已收到你的消息%s", m.FromUserName, m.FromUserId, m.MessageId), Time: at.Format("15:04")}, true
	default:
		return msgView{}, false
	}
}

// apiMessages 给前端轮询用，返回最近的消息
func apiMessages(w http.ResponseWriter, r *http.Request) {
	//获取cookie
	cookie, err := r.Cookie("sid")
	if err != nil {
		http.Error(w, "未登录", http.StatusUnauthorized)
		return
	}
	//验证cookie
	ss, ok := getSession(cookie.Value)
	if !ok {
		http.Error(w, "未登录", http.StatusUnauthorized)
		return
	}

	//遍历传输消息列表
	msgs := ss.snapshot()
	views := make([]msgView, 0, len(msgs))
	for _, mes := range msgs {
		if v, ok := ss.viewOf(mes.Meg, mes.At); ok {
			views = append(views, v)
		}
	}

	//遍历在线用户列表
	users := ss.snapshotUsers()
	sort.Slice(users, func(i, j int) bool {
		return users[i].UserId < users[j].UserId
	})
	userViews := make([]msgView, 0, len(users))
	for _, v := range users {
		userViews = append(userViews, msgView{
			UserId:   v.UserId,
			UserName: v.UserName,
		})
	}

	resp := messagesResp{
		Me:       msgView{UserId: ss.UserId, UserName: ss.UserName},
		Messages: views,
		Users:    userViews,
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	data, _ := json.Marshal(resp)
	w.Write(data)
}

// isFetch 判断请求是否由前端 fetch 发起
func isFetch(r *http.Request) bool {
	return r.Header.Get("X-Requested-With") == "fetch"
}

// sendReply 统一发送接口的收尾：fetch 请求只返回状态码，普通表单跳转页面
func sendReply(w http.ResponseWriter, r *http.Request, code int, redirectTo string) {
	if isFetch(r) {
		w.WriteHeader(code)
		return
	}
	http.Redirect(w, r, redirectTo, http.StatusSeeOther)
}

// 发送群聊信息
func sendall(w http.ResponseWriter, r *http.Request) {
	//获取cookie
	cookie, err := r.Cookie("sid")
	if err != nil {
		// 没登录就直接访问，属于正常行为，用 Debug 避免轮询刷屏
		slog.Debug("请求没有会话 Cookie", "path", r.URL.Path)
		sendReply(w, r, http.StatusUnauthorized, "/")
		return
	}

	//验证cookie
	session, ok := getSession(cookie.Value)
	if !ok {
		slog.Debug("会话已失效", "path", r.URL.Path)
		sendReply(w, r, http.StatusUnauthorized, "/")
		return
	}

	//读取浏览器上的信息
	r.ParseForm()
	content := r.FormValue("content")
	if content == "" {
		sendReply(w, r, http.StatusBadRequest, "/chat")
		return
	}

	//封装群发信息
	groupmes := message.SmsGPMessage{
		UserId:     session.UserId,
		UserName:   session.UserName,
		UserStatus: message.UserOnline,
		Content:    content,

		MessageId: utils.CreatMesId(session.UserId),
	}
	data, err := utils.BuildPkg(message.SmsGPMessageType, groupmes)
	if err != nil {
		slog.Error("序列化网页群聊失败", "user_id", session.UserId, "err", err)
		sendReply(w, r, http.StatusInternalServerError, "/chat")
		return
	}
	//此时data就是可直接发送的群发请求

	tf := utils.Transfer{
		Conn: session.Conn,
	}
	err = tf.WritePkg(data)
	if err != nil {
		slog.Warn("网页群聊发送失败", "user_id", session.UserId, "msg_id", groupmes.MessageId, "err", err)
		sendReply(w, r, http.StatusInternalServerError, "/chat")
		return
	}

	sendReply(w, r, http.StatusNoContent, "/chat")

}

// 发送私聊信息
func sendone(w http.ResponseWriter, r *http.Request) {
	//获取cookie
	cookie, err := r.Cookie("sid")
	if err != nil {
		// 没登录就直接访问，属于正常行为，用 Debug 避免轮询刷屏
		slog.Debug("请求没有会话 Cookie", "path", r.URL.Path)
		sendReply(w, r, http.StatusUnauthorized, "/")
		return
	}

	//验证cookie
	session, ok := getSession(cookie.Value)
	if !ok {
		slog.Debug("会话已失效", "path", r.URL.Path)
		sendReply(w, r, http.StatusUnauthorized, "/")
		return
	}

	//从浏览器上获取信息
	r.ParseForm()
	toUserId, err := strconv.Atoi(r.FormValue("toUserId"))
	if err != nil {
		// 用户在输入框里填了非数字，属于正常的手误
		slog.Debug("私聊收件人 ID 不是数字", "user_id", session.UserId, "input", r.FormValue("toUserId"))
		sendReply(w, r, http.StatusBadRequest, "/chat")
		return
	}
	content := r.FormValue("content")
	if content == "" {
		sendReply(w, r, http.StatusBadRequest, "/chat")
		return
	}

	//封装私聊信息
	toOneMes := message.SmsToUserMes{
		UserId:     session.UserId,
		UserName:   session.UserName,
		UserStatus: message.UserOnline,

		ToUserId: toUserId,
		Content:  content,

		MessageId: utils.CreatMesId(session.UserId),
	}

	data, err := utils.BuildPkg(message.SmsToUserMesType, toOneMes)
	if err != nil {
		slog.Error("序列化网页私聊失败", "user_id", session.UserId, "to_user_id", toUserId, "err", err)
		sendReply(w, r, http.StatusInternalServerError, "/chat")
		return
	}
	//此时data就是可直接发送的群发请求

	tf := utils.Transfer{
		Conn: session.Conn,
	}
	session.addPending(toOneMes.MessageId, data)
	err = tf.WritePkg(data)
	if err != nil {
		slog.Warn("网页私聊发送失败", "user_id", session.UserId, "to_user_id", toUserId, "msg_id", toOneMes.MessageId, "err", err)
		session.removePending(toOneMes.MessageId)
		sendReply(w, r, http.StatusInternalServerError, "/chat")
		return
	}

	sendReply(w, r, http.StatusNoContent, "/chat")
}

// 退出
func logout(w http.ResponseWriter, r *http.Request) {
	//获取cookie
	cookie, err := r.Cookie("sid")
	if err != nil {
		slog.Debug("退出请求没有会话 Cookie", "path", r.URL.Path)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	//验证cookie
	_, ok := getSession(cookie.Value)
	if !ok {
		slog.Debug("退出时会话已失效", "path", r.URL.Path)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	//删除map记录，断开conn连接
	delSession(cookie.Value)

	//服务端让会话失效
	//同时浏览器也要把旧凭证清理掉

	//清除cookie
	http.SetCookie(w, &http.Cookie{
		Name:   "sid",
		Value:  "",
		Path:   "/",
		MaxAge: -1,

		HttpOnly: true,
	})

	http.Redirect(w, r, "/", http.StatusSeeOther)
}
