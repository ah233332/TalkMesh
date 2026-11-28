package utils

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"

	"github.com/ah233332/TalkMesh/common/message"
)

/*
net.Pipe 同步 → 必须并发；
goroutine 里不能 Fatalf
失败时可能卡住 → 要想超时。
*/

// 测试正常创建包
func TestBuildPkg(t *testing.T) {
	loginmes := message.LoginMes{
		UserId:  114514,
		UserPwd: "qwe123",
	}

	//测试正常输入会不会出现错误
	data, err := BuildPkg(message.LoginMesType, loginmes)
	if err != nil {
		t.Fatalf("BuildPkg 返回错误: %v", err)
	}

	var mes message.Message
	//测试返回的data字节是否正常反序列化
	if err := json.Unmarshal(data, &mes); err != nil {
		t.Fatalf("外层不是合法 JSON: %v", err)
	}
	//测试mes类型是否正常
	if mes.Type != message.LoginMesType {
		t.Errorf("Type = %q, 期望 %q", mes.Type, message.LoginMesType)
	}

	var got message.LoginMes
	//测试mes能否正常反序列化
	if err := json.Unmarshal([]byte(mes.Data), &got); err != nil {
		t.Fatalf("Data 不是合法 JSON: %v", err)
	}
	//测试反序列化后的数据是否正常
	if got.UserId != loginmes.UserId || got.UserPwd != loginmes.UserPwd {
		t.Errorf("内层 = %+v, 期望 %+v", got, loginmes)
	}
}

// 测试创建错误的包
func TestBuilderrPKg(t *testing.T) {
	pkg := make(chan int)
	_, err := BuildPkg(message.LoginMesType, pkg)
	if err == nil {
		t.Fatalf("Build错误包包时应该报错")
	}
}

// 测试读取正常包
func TestReadPkg(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	payload := []byte(`{"type":"PingMes","data":"{}"}`)

	// 手工构造线上字节，不用 WritePkg
	go func() {
		head := make([]byte, 4)
		binary.BigEndian.PutUint32(head, uint32(len(payload)))
		client.Write(head)
		client.Write(payload)
	}()

	tf := Transfer{Conn: server}
	mes, err := tf.ReadPkg()
	if err != nil {
		t.Fatalf("ReadPkg: %v", err)
	}
	if mes.Type != message.PingMesType {
		t.Errorf("Type = %q, 期望 %q", mes.Type, message.PingMesType)
	}
	if mes.Data != "{}" {
		t.Errorf("Data = %q, 期望 {}", mes.Data)
	}
}

// 测试读取半包
func TestReadPKgHalfPkg(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	payload := []byte(`{"type":"PingMes","data":"{}"}`)
	head := make([]byte, 4)
	binary.BigEndian.PutUint32(head, uint32(len(payload)))

	go func() {
		client.Write(head[:2])
		client.Write(head[2:])
		mid := len(payload) / 2
		client.Write(payload[:mid])
		client.Write(payload[mid:])
	}()

	tf := Transfer{
		Conn: server,
	}
	mes, err := tf.ReadPkg()
	if err != nil {
		t.Fatalf("半包应该能正常读完: %v", err)
	}
	if mes.Type != message.PingMesType {
		t.Errorf("Type = %q, 期望 %q", mes.Type, message.PingMesType)
	}
	if mes.Data != "{}" {
		t.Errorf("Data = %q, 期望 {}", mes.Data)
	}
}

// 测试读取超长包
func TestReadPKgLongPkg(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		head := make([]byte, 4)
		binary.BigEndian.PutUint32(head, 9000)
		client.Write(head)

	}()

	tf := Transfer{
		Conn: server,
	}
	_, err := tf.ReadPkg()
	if err == nil {
		t.Fatal("超长包应该返回错误")
	}
}

// 测试读取空包
func TestReadPKg0Pkg(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	payload := []byte(nil)

	// 手工构造线上字节，不用 WritePkg
	go func() {
		head := make([]byte, 4)
		binary.BigEndian.PutUint32(head, 0)
		client.Write(head)
		client.Write(payload)
	}()

	tf := Transfer{Conn: server}
	_, err := tf.ReadPkg()
	if err == nil {
		t.Fatal("长度为0应该返回错误")
	}

}

// 测试写入正常包
func TestWritePKg(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	payload := []byte(`{"type":"Mes","data":"123"}`)

	go func() {
		tf := Transfer{Conn: client}
		if err := tf.WritePkg(payload); err != nil {
			t.Errorf("WritePkg: %v", err) // goroutine 里只能用 Errorf
		}
	}()

	// 手工读 4 字节长度头
	head := make([]byte, 4)
	if _, err := io.ReadFull(server, head); err != nil {
		t.Fatalf("读长度头: %v", err)
	}
	if got := binary.BigEndian.Uint32(head); got != uint32(len(payload)) {
		t.Fatalf("长度 = %d, 期望 %d", got, len(payload))
	}

	// 手工读包体
	body := make([]byte, len(payload))
	if _, err := io.ReadFull(server, body); err != nil {
		t.Fatalf("读包体: %v", err)
	}
	if !bytes.Equal(body, payload) {
		t.Errorf("包体 = %q, 期望 %q", body, payload)
	}

}

// 测试写入空包
func TestWrite0PKg(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	payload := []byte(nil)

	tf := Transfer{Conn: client}
	err := tf.WritePkg(payload)
	if err == nil {
		t.Fatal("写入空包应该报错")
	}

}

// 测试写入超长包
func TestWriteLongPKg(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	payload := make([]byte, 9000)

	tf := Transfer{Conn: client}
	err := tf.WritePkg(payload)
	if err == nil {
		t.Fatal("超过 8096 字节应该返回错误")
	}
}

// 测试IPFromAddr
func TestIPFromAddr(t *testing.T) {
	//表驱动测试
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"IPv4 带端口", "127.0.0.1:8899", "127.0.0.1"},
		{"IPv6 带端口", "[::1]:8899", "::1"},
		{"主机名带端口", "localhost:8899", "localhost"},
		{"端口为空", "127.0.0.1:", "127.0.0.1"},
		{"没有端口", "127.0.0.1", "127.0.0.1"},
		{"空串", "", ""},
		{"普通字符串", "no-port", "no-port"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IPFromAddr(tc.in); got != tc.want {
				t.Errorf("IPFromAddr(%q) = %q, 期望 %q", tc.in, got, tc.want)
			}
		})
	}
}
