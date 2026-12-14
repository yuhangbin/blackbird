package systemproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
)

// No paths, service IDs, preference dictionaries or commands cross XPC.
// Both the preimage and the restore journal come from the privileged side.
const helperVersion = 1

type request struct {
	Version        int
	Op             string
	Address, Token string
}

type response struct {
	Version     int
	Status      Status
	Conflict    *Conflict
	Error       string
	Managed     bool
	Pending     bool
	Interface   string
	SupportsTUN bool
}

type HelperServer struct {
	mu      sync.Mutex
	manager *Manager
	// Unique connection identity assigned by the listener, never by a client.
	owner    uint64
	tunOwner uint64
	tunnel   *os.File
}

func NewHelperServer(dir string) *HelperServer {
	return &HelperServer{manager: New(dir)}
}

func (s *HelperServer) Handle(id uint64, data []byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := response{Version: helperVersion, SupportsTUN: true}
	var q request
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if id == 0 || len(data) > 1024 || dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || q.Version != helperVersion {
		reply.Error = "无效的 Helper 请求或版本不匹配"
	} else {
		err := s.perform(id, q, &reply)
		if err != nil && !errors.As(err, &reply.Conflict) {
			reply.Error = err.Error()
		}
	}
	reply.Managed = s.owner == id && s.owner != 0
	result, _ := json.Marshal(reply)
	return result
}

func (s *HelperServer) perform(id uint64, q request, r *response) error {
	m := s.manager
	if q.Op != "enable" && (q.Address != "" || q.Token != "") {
		return errors.New("无效的 Helper 参数")
	}
	if q.Op == "ping" {
		_, err := os.Stat(m.path)
		r.Pending = s.owner != 0 || !os.IsNotExist(err)
		return nil
	}
	switch q.Op {
	case "tun-prepare":
		if s.tunnel != nil {
			return errBusy
		}
		file, err := platformPrepare()
		if err != nil {
			return err
		}
		s.tunnel, s.tunOwner = file, id
		r.Interface = file.Name()
		return nil
	case "tun-activate":
		if s.tunOwner != id || s.tunnel == nil {
			return errors.New("TUN 句柄已失效")
		}
		defer s.releaseTunnel()
		return platformActivate(s.tunnel)
	}
	if s.owner != 0 && s.owner != id {
		return errBusy
	}
	switch q.Op {
	case "status":
		var err error
		r.Status, err = m.Status()
		return err
	case "enable":
		if len(q.Address) > 64 || len(q.Token) > 64 {
			return errors.New("无效的代理参数")
		}
		err := m.Enable(q.Address, q.Token)
		if m.saved != nil {
			s.owner = id
		}
		return err
	case "disable":
		if s.owner != id {
			return nil
		}
		if err := m.Disable(); err != nil {
			return err
		}
		s.owner = 0
		return nil
	case "recover":
		if s.owner != 0 {
			return errBusy
		}
		if m.saved != nil {
			return m.Disable()
		}
		return m.Recover()
	default:
		return errors.New("未知的 Helper 操作")
	}
}

// XPC invalidation covers Ctrl+C, a crash and an abruptly closed terminal.
// A failed restore keeps the root-owned journal available to Recover.
func (s *HelperServer) Disconnect(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tunOwner == id && s.tunnel != nil {
		s.releaseTunnel()
	}
	if s.owner == id && id != 0 {
		_ = s.manager.Disable()
		s.owner = 0
	}
}

func (s *HelperServer) releaseTunnel() {
	s.tunnel.Close()
	s.tunOwner, s.tunnel = 0, nil
}
