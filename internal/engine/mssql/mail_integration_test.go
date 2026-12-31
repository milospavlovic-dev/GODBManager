//go:build integration

package mssql

import (
	"bufio"
	"context"
	"encoding/base64"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// smtpServer takes mails on this computer and keeps what it was told.
type smtpServer struct {
	net.Listener
	mu   sync.Mutex
	text string
	file string
}

func (m *smtpServer) said() string {
	if m.file != "" {
		time.Sleep(time.Second) // it comes over the network
		b, _ := os.ReadFile(m.file)
		return string(b)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.text
}

func (m *smtpServer) serve() {
	for {
		c, err := m.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(20 * time.Second))
			say := func(s string) { c.Write([]byte(s + "\r\n")) }
			say("220 test")
			data, login := false, 0
			for in := bufio.NewScanner(c); in.Scan(); {
				l := in.Text()
				m.mu.Lock()
				m.text += l + "\n"
				m.mu.Unlock()
				switch u := strings.ToUpper(l); {
				case data:
					if l == "." {
						data = false
						say("250 ok")
					}
				case login > 0:
					if login--; login == 1 {
						say("334 UGFzc3dvcmQ6")
					} else {
						say("235 ok")
					}
				case strings.HasPrefix(u, "EHLO"):
					say("250-test\r\n250 AUTH LOGIN")
				case strings.HasPrefix(u, "AUTH LOGIN "):
					login = 1
					say("334 UGFzc3dvcmQ6")
				case strings.HasPrefix(u, "AUTH LOGIN"):
					login = 2
					say("334 VXNlcm5hbWU6")
				case u == "DATA":
					data = true
					say("354 go on")
				case u == "QUIT":
					say("221 bye")
					return
				default:
					say("250 ok")
				}
			}
		}()
	}
}

func TestDatabaseMail(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	// The address of this computer, as the server sees it.
	var me string
	if err := srv.meta.QueryRowContext(ctx, "SELECT client_net_address FROM sys.dm_exec_connections WHERE session_id = @@SPID").Scan(&me); err != nil {
		t.Fatal(err)
	}
	const name, name2 = "godbm test'mail", "godbm test mail 2"
	first, err := srv.Mail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	drop := func() {
		c := context.WithoutCancel(ctx)
		x, err := srv.Mail(c)
		if err != nil {
			t.Error(err)
			return
		}
		for _, p := range x.Profiles {
			if p.Name == name || p.Name == name2 {
				if err := srv.DeleteMail(c, p.ID); err != nil {
					t.Error(err)
				}
			}
		}
	}
	drop()
	defer func() {
		drop()
		if !first.Enabled { // as it was
			srv.meta.ExecContext(context.WithoutCancel(ctx), "EXEC sys.sp_configure N'show advanced options', 1; RECONFIGURE; EXEC sys.sp_configure N'Database Mail XPs', 0; RECONFIGURE; EXEC sys.sp_configure N'show advanced options', 0; RECONFIGURE;")
		}
	}()
	save := func(p engine.MailProfile, password string) engine.MailProfile {
		t.Helper()
		script, err := srv.MailScript(ctx, p, password)
		if err != nil {
			t.Fatal(err)
		}
		if password != "" && strings.Contains(script, password) {
			t.Error("the password is in the script")
		}
		if err := srv.SaveMail(ctx, p, password, script); err != nil {
			t.Fatalf("%v\n%s", err, script)
		}
		x, err := srv.Mail(ctx)
		if err != nil || !x.Enabled {
			t.Fatal(x, err)
		}
		for _, o := range x.Profiles {
			if o.Name == p.Name {
				return o
			}
		}
		t.Fatal("no profile", p.Name)
		return p
	}
	send := func(p engine.MailProfile) engine.MailItem {
		t.Helper()
		id, err := srv.TestMail(ctx, p.ID, "dba@example.invalid")
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 80; i++ {
			x, err := srv.Mail(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range x.Mails {
				if m.ID == id && (m.State == "sent" || m.Error != "") {
					return m
				}
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Fatal("no answer about the mail")
		return engine.MailItem{}
	}

	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	smtp := &smtpServer{Listener: l}
	go smtp.serve()
	port := l.Addr().(*net.TCPAddr).Port
	// Or a mail server for tests that runs beside the database server, when a
	// firewall is between it and this computer: its port there, and the file
	// here with what it was told (testdata/smtp-sink.py).
	if f := os.Getenv("GODBM_TEST_SMTP_LOG"); f != "" {
		smtp.file = f
		me = "127.0.0.1"
		if port, err = strconv.Atoi(os.Getenv("GODBM_TEST_SMTP_PORT")); err != nil {
			t.Fatal(err)
		}
	}
	const password = "Geheim-1'x"
	p := save(engine.MailProfile{Name: name, Email: "sql@example.invalid", Display: "SQL Server", Server: me, Port: port, Auth: engine.MailPassword, User: "mailer"}, password)
	if p.Auth != engine.MailPassword || p.User != "mailer" || p.Accounts != 1 {
		t.Errorf("read back: %+v", p)
	}
	if m := send(p); m.State != "sent" {
		if smtp.said() == "" {
			t.Skip("the server cannot reach this computer: ", m.Error)
		}
		t.Fatalf("%+v\n%s", m, smtp.said())
	}
	coded := base64.StdEncoding.EncodeToString([]byte(password))
	if s := smtp.said(); !strings.Contains(s, "RCPT TO:<dba@example.invalid>") || strings.Count(s, coded) != 1 {
		t.Errorf("the mail server was told:\n%s", s)
	}
	// Another name and no password typed: the old one is still used.
	p.Name, p.Display = name2, "New"
	p = save(p, "")
	if m := send(p); m.State != "sent" || strings.Count(smtp.said(), coded) != 2 {
		t.Errorf("password not kept: %+v\n%s", m, smtp.said())
	}
	// Nobody answers there: the reason is told.
	l.Close()
	p.Port, p.Auth = 1, engine.MailAnonymous
	p = save(p, "")
	if m := send(p); m.State == "sent" || m.Error == "" || strings.Contains(m.Error, "StackTrace") {
		t.Errorf("no server: %+v", m)
	} else {
		t.Log(m.Error)
	}
}
