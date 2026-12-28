//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package notify

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"mime"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// FakeSMTPOptions 控制假 SMTP 服务器的可选行为（默认纯明文、无 AUTH、正常收信）。
type FakeSMTPOptions struct {
	TLSConfig      *tls.Config // 非 nil 时在 EHLO 中声明 STARTTLS 并按需升级连接
	ImplicitTLS    bool        // 接受连接后立即 TLS 握手（隐式 TLS，需同时提供 TLSConfig）
	FailDataCount  int         // 前 N 次 DATA 阶段直接断连
	AlwaysFailData bool        // 每次 DATA 阶段都断连
}

// FakeMessage 是假 SMTP 服务器收到并解析出的一封邮件。
type FakeMessage struct {
	Raw     []byte
	From    string
	To      []string
	Subject string
	Body    string
	Header  mail.Header
}

// FakeSMTP 是最小可用的测试 SMTP 服务器：支持 EHLO/HELO/MAIL/RCPT/DATA/QUIT，
// 可选 STARTTLS / 隐式 TLS 与 DATA 阶段失败注入，并记录连接次数与收到的邮件。
type FakeSMTP struct {
	Host string
	Port int
	Addr string

	opts FakeSMTPOptions
	ln   net.Listener

	closeOnce sync.Once
	mu        sync.Mutex
	conns     map[net.Conn]struct{}
	received  []FakeMessage
	connCount int
	failData  int
}

// StartFakeSMTP 在 127.0.0.1 随机端口启动假 SMTP 服务器，并在用例结束时关闭。
func StartFakeSMTP(t *testing.T, opts FakeSMTPOptions) *FakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake smtp listen: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	f := &FakeSMTP{
		Host:     "localhost",
		Port:     addr.Port,
		Addr:     ln.Addr().String(),
		opts:     opts,
		ln:       ln,
		conns:    make(map[net.Conn]struct{}),
		failData: opts.FailDataCount,
	}
	go f.acceptLoop()
	t.Cleanup(f.Close)
	return f
}

// Close 关闭监听与所有活动连接（重复调用为空操作）。
func (f *FakeSMTP) Close() {
	f.closeOnce.Do(func() {
		_ = f.ln.Close()
		f.mu.Lock()
		for conn := range f.conns {
			_ = conn.Close()
		}
		f.mu.Unlock()
	})
}

// Messages 返回已收到邮件的副本。
func (f *FakeSMTP) Messages() []FakeMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]FakeMessage, len(f.received))
	copy(out, f.received)
	return out
}

// Connections 返回累计接受的连接数（含失败的握手/中断连接）。
func (f *FakeSMTP) Connections() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connCount
}

func (f *FakeSMTP) acceptLoop() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns[conn] = struct{}{}
		f.connCount++
		f.mu.Unlock()
		go func() {
			defer func() {
				_ = conn.Close()
				f.mu.Lock()
				delete(f.conns, conn)
				f.mu.Unlock()
			}()
			f.serveConn(conn)
		}()
	}
}

func (f *FakeSMTP) serveConn(conn net.Conn) {
	tlsActive := false
	if f.opts.ImplicitTLS && f.opts.TLSConfig != nil {
		tc := tls.Server(conn, f.opts.TLSConfig)
		if err := tc.Handshake(); err != nil {
			return
		}
		conn = tc
		tlsActive = true
	}
	r := bufio.NewReader(conn)
	write := func(s string) error {
		_, err := conn.Write([]byte(s))
		return err
	}
	if err := write("220 localhost fake ESMTP\r\n"); err != nil {
		return
	}

	var from string
	var rcpts []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			lines := []string{"250-localhost", "250-SIZE 10485760"}
			if f.opts.TLSConfig != nil && !tlsActive {
				lines = append(lines, "250-STARTTLS")
			}
			lines = append(lines, "250 OK")
			if err := write(strings.Join(lines, "\r\n") + "\r\n"); err != nil {
				return
			}
		case strings.HasPrefix(upper, "HELO"):
			if err := write("250 localhost\r\n"); err != nil {
				return
			}
		case upper == "STARTTLS":
			if f.opts.TLSConfig == nil || tlsActive {
				if err := write("502 command not implemented\r\n"); err != nil {
					return
				}
				continue
			}
			if err := write("220 Ready to start TLS\r\n"); err != nil {
				return
			}
			tc := tls.Server(conn, f.opts.TLSConfig)
			if err := tc.Handshake(); err != nil {
				return
			}
			conn = tc
			r = bufio.NewReader(conn)
			tlsActive = true
		case strings.HasPrefix(upper, "MAIL FROM:"):
			from = extractAngleAddr(trimmed)
			rcpts = nil
			if err := write("250 OK\r\n"); err != nil {
				return
			}
		case strings.HasPrefix(upper, "RCPT TO:"):
			rcpts = append(rcpts, extractAngleAddr(trimmed))
			if err := write("250 OK\r\n"); err != nil {
				return
			}
		case strings.HasPrefix(upper, "AUTH"):
			if err := write("535 5.7.0 authentication not supported\r\n"); err != nil {
				return
			}
		case upper == "DATA":
			if f.failCurrentData() {
				// 直接断连，模拟 DATA 阶段失败。
				return
			}
			if err := write("354 End data with <CR><LF>.<CR><LF>\r\n"); err != nil {
				return
			}
			data, err := readDotData(r)
			if err != nil {
				return
			}
			f.record(from, rcpts, data)
			from = ""
			rcpts = nil
			if err := write("250 OK queued\r\n"); err != nil {
				return
			}
		case upper == "RSET":
			from = ""
			rcpts = nil
			if err := write("250 OK\r\n"); err != nil {
				return
			}
		case upper == "NOOP":
			if err := write("250 OK\r\n"); err != nil {
				return
			}
		case upper == "QUIT":
			_ = write("221 Bye\r\n")
			return
		case upper == "":
			// 忽略空行
		default:
			if err := write("502 command not implemented\r\n"); err != nil {
				return
			}
		}
	}
}

func (f *FakeSMTP) failCurrentData() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opts.AlwaysFailData {
		return true
	}
	if f.failData > 0 {
		f.failData--
		return true
	}
	return false
}

func (f *FakeSMTP) record(from string, rcpts []string, raw []byte) {
	msg := FakeMessage{
		Raw:  append([]byte(nil), raw...),
		From: from,
		To:   append([]string(nil), rcpts...),
	}
	if parsed, err := mail.ReadMessage(bytes.NewReader(raw)); err == nil {
		msg.Header = parsed.Header
		dec := new(mime.WordDecoder)
		if subj, err := dec.DecodeHeader(parsed.Header.Get("Subject")); err == nil {
			msg.Subject = subj
		} else {
			msg.Subject = parsed.Header.Get("Subject")
		}
		body, _ := io.ReadAll(parsed.Body)
		if strings.Contains(strings.ToLower(parsed.Header.Get("Content-Transfer-Encoding")), "base64") {
			if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(body))); err == nil {
				msg.Body = string(decoded)
			} else {
				msg.Body = string(body)
			}
		} else {
			msg.Body = string(body)
		}
	}
	f.mu.Lock()
	f.received = append(f.received, msg)
	f.mu.Unlock()
}

func extractAngleAddr(line string) string {
	start := strings.IndexByte(line, '<')
	end := strings.IndexByte(line, '>')
	if start >= 0 && end > start {
		return line[start+1 : end]
	}
	if colon := strings.IndexByte(line, ':'); colon >= 0 {
		return strings.TrimSpace(line[colon+1:])
	}
	return strings.TrimSpace(line)
}

func readDotData(r *bufio.Reader) ([]byte, error) {
	var buf bytes.Buffer
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if line == ".\r\n" || line == ".\n" {
			break
		}
		if strings.HasPrefix(line, "..") {
			line = line[1:]
		}
		buf.WriteString(line)
	}
	return buf.Bytes(), nil
}

// NewFakeTLS 生成自签名 localhost 证书：返回服务端 tls.Config 与只信任该证书的客户端根池。
func NewFakeTLS(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate tls key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create tls certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse tls certificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	server := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	}
	return server, pool
}
