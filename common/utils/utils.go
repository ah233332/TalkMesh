package utils

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/ah233332/TalkMesh/common/message"
)

type Transfer struct {
	Conn    net.Conn
	Buf     [8096]byte
	Timeout time.Duration // 每次 ReadPkg 的读超时；0 表示不超时
}

// ReadPkg 从 t.Conn 读取一个完整的数据包。
// 先用 io.ReadFull 读满 4 字节大端长度头并转换为 pkgLen，校验 pkgLen 不超过缓冲区大小（当前 8096 字节），
// 再用 io.ReadFull 读满包体，最后把 JSON 反序列化为 message.Message。
// 连接读取失败、长度非法或反序列化失败时返回 error，调用方应关闭该连接。
// 每次调用都会按 Timeout 重设连接的读超时：大于 0 设置新的截止时间，否则清除。
func (t *Transfer) ReadPkg() (mes message.Message, err error) {
	if t.Timeout > 0 {
		if err = t.Conn.SetReadDeadline(time.Now().Add(t.Timeout)); err != nil {
			return
		}
	} else {
		// 同一连接会被登录和收消息两个阶段复用，
		// 这里必须显式清除上一阶段留下的 deadline，否则会沿用登录时的 5 秒限制
		err = t.Conn.SetReadDeadline(time.Time{})
		if err != nil {
			return
		}
	}

	_, err = io.ReadFull(t.Conn, t.Buf[:4])
	if err != nil {
		err = fmt.Errorf("t.Conn ioreadfull err=%w", err)
		return
	}

	//把buf[:4]转成一个uint32类型
	var pkgLen uint32
	pkgLen = binary.BigEndian.Uint32(t.Buf[:4])
	//binary 包实现了数字与字节序列之间的简单转换
	//判断pkglen是否合法
	if int(pkgLen) == 0 || int(pkgLen) > len(t.Buf) {
		err = fmt.Errorf("pkgLen长度错误:%d", int(pkgLen))
		return
	}

	//根据pkgLen读取消息内容
	//io.ReadFull 要么读满成功，要么返回错误
	_, err = io.ReadFull(t.Conn, t.Buf[:pkgLen]) //从conn读取pkgLen个字节到buf里面
	if err != nil {
		err = fmt.Errorf("t.Conn ioreadfull err=%w", err)
		return
	}

	//t.buf  反序列化成 Message类型
	err = json.Unmarshal(t.Buf[:pkgLen], &mes)
	if err != nil {
		err = fmt.Errorf("unmarshal err=%w", err)
		return
	}

	return

}

// 把 4 字节大端长度头和 data 本体拼进同一块内存，一次 Write 发出去（一次系统调用）。
// 接收端 ReadPkg 用 io.ReadFull 按「4 字节头 + dataLen 字节正文」精确切分，
// 所以发送端写几次、怎么拼都不影响切分——TCP 是字节流，本身没有消息边界。
func (t *Transfer) WritePkg(data []byte) (err error) {
	//1.算长度
	var dataLen uint32
	dataLen = uint32(len(data))

	//校验：0 长度非法；上限与 ReadPkg 共用 t.Buf，两边必须一致，否则出现「发送端能发、接收端读不了」
	if int(dataLen) == 0 || int(dataLen) > len(t.Buf) {
		err = fmt.Errorf("dataLen长度错误:%d", int(dataLen))
		return
	}

	pkg := make([]byte, 4, 4+len(data))
	binary.BigEndian.PutUint32(pkg[:4], dataLen)
	pkg = append(pkg, data...)

	n, err := t.Conn.Write(pkg)
	if n != int(dataLen)+4 || err != nil {
		// 对端已断开时这是必然结果，属于常态，用 Debug 避免断线瞬间刷屏；
		// 调用方会据此关闭连接，真正的生命周期事件由上层按 Info 记录。
		slog.Debug("写入数据包失败", "addr", t.Conn.RemoteAddr().String(), "err", err)
		return
	}
	return
}

// 制作包包，返回直接可发送的data
func BuildPkg(mesType string, payload any) ([]byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}
	mes := message.Message{
		Type: mesType,
		Data: string(data),
	}
	data, err = json.Marshal(mes)
	if err != nil {
		return nil, fmt.Errorf("marshal mes: %w", err)
	}
	return data, err
}

// 切割分离出IP地址
func IPFromAddr(addr string) string {
	ip, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return ip
}
