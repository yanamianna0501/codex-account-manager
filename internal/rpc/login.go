package rpc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/yanamianna0501/codex-account-manager/internal/paths"
	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

func Logout(parent context.Context, p paths.Paths, slot string) error {
	home, e := p.AuthHome(slot)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	c, e := connect(ctx, home, p.Bin)
	if e != nil {
		return e
	}
	defer c.close()
	if _, e = p.AuthHome(slot); e != nil {
		return e
	}
	_, e = c.call(ctx, "account/logout", nil)
	return e
}

type session struct {
	data   M
	cancel context.CancelFunc
	done   chan struct{}
}

type LoginSessionManager struct {
	mu              sync.Mutex
	p               paths.Paths
	sessions        map[string]*session
	complete        func(string)
	OnLogin         func(M, int64) error
	OnAuthenticated func(string) error
	TTL             time.Duration
	stopping        bool
}

func NewLogins(p paths.Paths, complete func(string)) *LoginSessionManager {
	return &LoginSessionManager{p: p, sessions: map[string]*session{}, complete: complete, TTL: 10 * time.Minute}
}

func (m *LoginSessionManager) Active(homes map[string]string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.data["status"] != "pending" {
			continue
		}
		name := wire.Str(s.data["slot"])
		if _, ok := homes[name]; ok {
			return true
		}
		for _, id := range homes {
			if id != "" && paths.Key(m.p.Slot(name)) == paths.DirectoryKey(id) {
				return true
			}
		}
	}
	return false
}

func (m *LoginSessionManager) Start(parent context.Context, slot, mode string) (M, error) {
	home, e := m.p.AuthHome(slot)
	if e != nil {
		return nil, e
	}
	if mode != "chatgpt" && mode != "chatgptDeviceCode" {
		return nil, wire.Bad("登录方式无效")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return nil, wire.RPC("服务正在关闭")
	}
	for id, s := range m.sessions {
		if s.data["status"] == "pending" {
			if s.data["slot"] == slot {
				return nil, wire.RPC("该槽位正在登录")
			}
		} else if wire.Num(s.data["expiresAt"]) < wire.Now() {
			delete(m.sessions, id)
		}
	}
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	c, e := connect(ctx, home, m.p.Bin)
	if e != nil {
		return nil, e
	}
	if _, e = m.p.AuthHome(slot); e != nil {
		c.close()
		return nil, e
	}
	raw, e := c.call(ctx, "account/login/start", M{"type": mode})
	if e != nil {
		c.close()
		return nil, e
	}
	data := wire.Obj(raw)
	fields := []string{"loginId", "authUrl"}
	if mode == "chatgptDeviceCode" {
		fields = []string{"loginId", "verificationUrl", "userCode"}
	}
	var b [24]byte
	rand.Read(b[:])
	id := base64.RawURLEncoding.EncodeToString(b[:])
	info := M{"sessionId": id, "slot": slot, "status": "pending", "type": mode, "expiresAt": wire.Now() + m.TTL.Seconds()}
	for _, k := range fields {
		if data["type"] != mode || wire.Str(data[k]) == "" {
			c.close()
			return nil, wire.RPC("登录响应无效")
		}
		info[k] = data[k]
	}
	watch, stop := context.WithTimeout(parent, m.TTL)
	s := &session{info, stop, make(chan struct{})}
	m.sessions[id] = s
	go m.watch(watch, s, c, slot, home)
	return maps.Clone(info), nil
}

func (m *LoginSessionManager) watch(ctx context.Context, s *session, c *client, slot, home string) {
	defer close(s.done)
	defer s.cancel()
	status := "failed"
	var message any = "登录连接中断"
loop:
	for {
		var msg M
		if ctx.Err() == nil && len(c.pending) > 0 {
			msg = c.pending[0]
			c.pending = c.pending[1:]
		} else {
			select {
			case <-ctx.Done():
				status = "canceled"
				message = "已取消"
				if ctx.Err() == context.DeadlineExceeded {
					message = "登录已超时"
				}
				cancel, stop := context.WithTimeout(context.Background(), 2*time.Second)
				c.call(cancel, "account/login/cancel", M{"loginId": s.data["loginId"]})
				stop()
				break loop
			case msg = <-c.stream:
				if msg == nil {
					break loop
				}
			}
		}
		params := wire.Obj(msg["params"])
		switch msg["method"] {
		case "account/updated":
			m.mu.Lock()
			s.data["authMode"] = params["authMode"]
			s.data["planType"] = params["planType"]
			m.mu.Unlock()
		case "account/login/completed":
			if params["loginId"] != nil && params["loginId"] != s.data["loginId"] {
				continue
			}
			if params["success"] == true {
				status = "completed"
				message = nil
			} else {
				message = "授权失败，请重新登录"
			}
			break loop
		}
	}
	if status == "completed" && m.OnAuthenticated != nil {
		if e := m.OnAuthenticated(slot); e != nil {
			m.mu.Lock()
			s.data["warning"] = "登录成功，但未能保存账号切换时间，请检查管理器目录。"
			m.mu.Unlock()
		}
	}
	if status == "completed" && paths.CheckCLI(home) != nil {
		status = "failed"
		message = "登录后凭据文件或目录不安全"
	}
	// Bind the timestamp to the identity returned by this login connection,
	// before the slot can be reused. The completion callback also runs on cancel.
	if status == "completed" && m.OnLogin != nil {
		at := time.Now().Unix()
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		account, e := c.readAccount(read)
		cancel()
		if e != nil || m.OnLogin(account, at) != nil {
			m.mu.Lock()
			if s.data["warning"] == nil {
				s.data["warning"] = "登录成功，但未能记录账号登录日期"
			}
			m.mu.Unlock()
		}
	}
	c.close()
	if m.complete != nil {
		m.complete(slot)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range []string{"authUrl", "verificationUrl", "userCode"} {
		delete(s.data, k)
	}
	s.data["status"] = status
	s.data["error"] = message
}

func (m *LoginSessionManager) Get(id string) (M, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil {
		return nil, os.ErrNotExist
	}
	return maps.Clone(s.data), nil
}

func (m *LoginSessionManager) Cancel(id string) (M, error) {
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	if s != nil {
		s.cancel()
		<-s.done
	}
	return m.Get(id)
}

func (m *LoginSessionManager) Shutdown() {
	m.mu.Lock()
	m.stopping = true
	sessions := maps.Clone(m.sessions)
	m.mu.Unlock()
	for _, s := range sessions {
		s.cancel()
	}
	for _, s := range sessions {
		<-s.done
	}
}
