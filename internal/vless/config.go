// Package vless implements the TCP client for VLESS with REALITY and Vision.
package vless

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const flow = "xtls-rprx-vision"

type Config struct {
	Address     string `json:"address"`
	ServerName  string `json:"server_name"`
	Fingerprint string `json:"fingerprint"`
	UUID        string `json:"uuid"`
	PublicKey   string `json:"public_key"`
	ShortID     string `json:"short_id"`
}

type credentials struct {
	user [16]byte
	key  [32]byte
	sid  [8]byte
}

func Parse(u *url.URL) (*Config, error) {
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errors.New("无效的查询参数")
	}
	tx := strings.ToLower(q.Get("type"))
	if tx != "" && tx != "raw" && tx != "tcp" {
		return nil, errors.New("仅支持 TCP")
	}
	if h := q.Get("headerType"); h != "" && h != "none" {
		return nil, errors.New("不支持额外的 TCP 头")
	}
	if q.Get("security") != "reality" {
		return nil, errors.New("仅支持 REALITY")
	}
	if q.Get("flow") != flow {
		return nil, errors.New("仅支持 Vision")
	}
	if e := q.Get("encryption"); e != "" && e != "none" {
		return nil, errors.New("仅支持 encryption=none")
	}
	if q.Get("pqv") != "" {
		return nil, errors.New("暂不支持额外的 ML-DSA 校验")
	}
	cfg := &Config{Address: u.Host, ServerName: q.Get("sni"), Fingerprint: strings.ToLower(q.Get("fp")), UUID: u.User.Username(), PublicKey: q.Get("pbk"), ShortID: q.Get("sid")}
	if cfg.ServerName == "" {
		cfg.ServerName = u.Hostname()
	}
	if cfg.Fingerprint == "" {
		cfg.Fingerprint = "chrome"
	}
	if _, err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c Config) validate() (credentials, error) {
	var cred credentials
	host, port, err := net.SplitHostPort(c.Address)
	n, e := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || e != nil || n == 0 || c.ServerName == "" {
		return cred, errors.New("无效的服务器地址")
	}
	if _, ok := fingerprints[c.Fingerprint]; !ok {
		return cred, errors.New("不支持该 TLS 指纹")
	}
	uid, err := hex.DecodeString(strings.ReplaceAll(c.UUID, "-", ""))
	if err != nil || len(uid) != 16 {
		return cred, errors.New("无效的 UUID")
	}
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(c.PublicKey, "="))
	if err != nil || len(key) != 32 {
		return cred, errors.New("无效的 REALITY 公钥")
	}
	sid, err := hex.DecodeString(c.ShortID)
	if err != nil || len(sid) > 8 {
		return cred, errors.New("无效的 short ID")
	}
	copy(cred.user[:], uid)
	copy(cred.key[:], key)
	copy(cred.sid[:], sid)
	return cred, nil
}
