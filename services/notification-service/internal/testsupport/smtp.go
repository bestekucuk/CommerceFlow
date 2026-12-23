package testsupport

import (
	"bufio"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
)

// Drop as a reply closes the connection instead of answering.
const Drop = "drop"

// Mail is one message the scripted server accepted.
type Mail struct {
	Rcpt []string
	Data string
}

// SMTPServer is a minimal SMTP server whose replies a test can script. Stages: GREETING,
// EHLO, MAIL, RCPT, DATA, BODY (the reply after the message), RSET, NOOP, QUIT.
type SMTPServer struct {
	Addr string

	mu       sync.Mutex
	replies  map[string]string
	beforeOK func() // runs before the BODY reply
	mails    []Mail
}

// NewSMTPServer starts a server that lives as long as the test.
func NewSMTPServer(t testing.TB) *SMTPServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &SMTPServer{Addr: l.Addr().String(), replies: map[string]string{}}
	var wg sync.WaitGroup
	var conns sync.Map
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns.Store(c, true)
			wg.Go(func() { s.serve(c) })
		}
	})
	t.Cleanup(func() {
		_ = l.Close()
		conns.Range(func(c, _ any) bool { _ = c.(net.Conn).Close(); return true })
		wg.Wait()
	})
	return s
}

// Reply scripts the answer of a stage; "" restores the normal one.
func (s *SMTPServer) Reply(stage, reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies[stage] = reply
}

// BeforeAccept sets a function that runs after the message arrived, before it is accepted.
func (s *SMTPServer) BeforeAccept(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforeOK = f
}

// Mails returns the accepted messages.
func (s *SMTPServer) Mails() []Mail {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Mail(nil), s.mails...)
}

func (s *SMTPServer) serve(c net.Conn) {
	defer c.Close()
	in := bufio.NewReader(c)
	say := func(stage, normal string) (ok bool) {
		s.mu.Lock()
		r := s.replies[stage]
		s.mu.Unlock()
		if r == Drop {
			return false
		}
		if r == "" {
			r = normal
		}
		_, err := io.WriteString(c, r+"\r\n")
		return err == nil
	}
	accepted := func(stage string) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.replies[stage] == ""
	}
	if !say("GREETING", "220 test ESMTP") {
		return
	}
	var m Mail
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		verb, rest, _ := strings.Cut(line, " ")
		ok := true
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			ok = say("EHLO", "250-test\r\n250 8BITMIME")
		case "MAIL":
			m = Mail{}
			ok = say("MAIL", "250 ok")
		case "RCPT":
			if accepted("RCPT") {
				_, addr, _ := strings.Cut(rest, ":")
				m.Rcpt = append(m.Rcpt, strings.Trim(strings.Fields(addr)[0], "<>"))
			}
			ok = say("RCPT", "250 ok")
		case "DATA":
			start := accepted("DATA")
			ok = say("DATA", "354 go ahead")
			if !ok || !start {
				break
			}
			var b strings.Builder
			for {
				l, err := in.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(l, "\r\n") == "." {
					break
				}
				b.WriteString(strings.TrimPrefix(l, "."))
			}
			s.mu.Lock()
			hook := s.beforeOK
			s.mu.Unlock()
			if hook != nil {
				hook()
			}
			if accepted("BODY") {
				m.Data = b.String()
				s.mu.Lock()
				s.mails = append(s.mails, m)
				s.mu.Unlock()
			}
			ok = say("BODY", "250 queued")
		case "RSET":
			ok = say("RSET", "250 ok")
		case "NOOP":
			ok = say("NOOP", "250 ok")
		case "QUIT":
			say("QUIT", "221 bye")
			return
		default:
			ok = say("OTHER", "502 not implemented")
		}
		if !ok {
			return
		}
	}
}
