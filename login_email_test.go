package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testLoginImage(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 32, 32))))
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestLoginEmailRejectsInvalidImage(t *testing.T) {
	e := loginEmail{from: "sender@example.com", to: "admin@example.com"}
	for _, src := range []string{"", "https://example.com/qr", "data:image/png;base64,AA=="} {
		_, err := e.message(src, time.Now())
		require.Error(t, err)
	}
}

// 使用本地 TLS 收件端，验证实际发送的 MIME 正文和图片，无需外部邮箱。
func TestLoginEmailSMTP(t *testing.T) {
	for _, kind := range []string{"login", "verification"} {
		t.Run(kind, func(t *testing.T) { testCodeEmail(t, kind) })
	}
}

func testCodeEmail(t *testing.T, kind string) {
	cert := httptest.NewTLSServer(nil)
	defer cert.Close()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: cert.TLS.Certificates})
	require.NoError(t, err)
	defer ln.Close()
	roots := x509.NewCertPool()
	roots.AddCert(cert.Certificate())
	t.Setenv("SMTP_HOST", "127.0.0.1")
	t.Setenv("SMTP_PORT", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	t.Setenv("SMTP_USER", "sender@example.com")
	t.Setenv("SMTP_PASSWORD", "fixture")
	t.Setenv("SMTP_FROM", "")
	t.Setenv("XHS_LOGIN_EMAIL_TO", "admin@example.com")
	e, err := loginEmailFromEnv()
	require.NoError(t, err)
	e.client.SetSSL(true)
	require.NoError(t, e.client.SetTLSConfig(&tls.Config{RootCAs: roots, ServerName: "127.0.0.1"}))
	incoming := make(chan []byte, 1)
	go func() {
		defer close(incoming)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		c := textproto.NewConn(conn)
		_ = c.PrintfLine("220 localhost")
		authenticated, recipient := false, false
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				_ = c.PrintfLine("250-localhost")
				_ = c.PrintfLine("250 AUTH PLAIN")
			case strings.HasPrefix(line, "AUTH PLAIN "):
				authenticated = true
				_ = c.PrintfLine("235 OK")
			case strings.HasPrefix(line, "RCPT TO:"):
				recipient = strings.Contains(line, "<admin@example.com>")
				_ = c.PrintfLine("250 OK")
			case line == "DATA":
				if !authenticated || !recipient {
					return
				}
				_ = c.PrintfLine("354 send")
				data, err := c.ReadDotBytes()
				if err != nil {
					return
				}
				incoming <- data
				_ = c.PrintfLine("250 OK")
			case line == "QUIT":
				_ = c.PrintfLine("221 bye")
				return
			default:
				_ = c.PrintfLine("250 OK")
			}
		}
	}()
	src := testLoginImage(t)
	send := e.send
	if kind == "verification" {
		send = e.sendVerification
	}
	err = send(t.Context(), src, time.Date(2027, 1, 1, 1, 2, 3, 0, time.UTC))
	require.NoError(t, err)
	data := <-incoming
	msg, err := mail.ReadMessage(bytes.NewReader(data))
	require.NoError(t, err)
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/related", mediaType)
	parts := multipart.NewReader(msg.Body, params["boundary"])
	html, err := parts.NextPart()
	require.NoError(t, err)
	body, err := io.ReadAll(html)
	require.NoError(t, err)
	require.Contains(t, string(body), "cid:"+kind+".png")
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	require.NoError(t, err)
	if kind == "verification" {
		require.Contains(t, subject, "安全验证")
		require.Contains(t, string(body), "身份验证")
		require.NotContains(t, string(body), "get_login_qrcode")
	} else {
		require.Contains(t, subject, "登录已失效")
		require.Contains(t, string(body), "get_login_qrcode")
	}
	require.Contains(t, string(body), "09:02:03")
	file, err := parts.NextPart()
	require.NoError(t, err)
	require.Equal(t, "<"+kind+".png>", file.Header.Get("Content-ID"))
	require.Contains(t, file.Header.Get("Content-Disposition"), "inline")
	img, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, file))
	require.NoError(t, err)
	require.Equal(t, src, fmt.Sprintf("data:image/png;base64,%s", base64.StdEncoding.EncodeToString(img)))
}
