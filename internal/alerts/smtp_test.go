package alerts

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
)

// fakeSMTP accepts one message on 127.0.0.1 without TLS (allowed only for a
// mail server on this machine) and returns the session transcript.
func fakeSMTP(t *testing.T) (port int, done <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ch := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			ch <- ""
			return
		}
		defer c.Close()
		var log strings.Builder
		r := bufio.NewReader(c)
		say := func(s string) { c.Write([]byte(s + "\r\n")) }
		say("220 fake ESMTP")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			log.WriteString(line)
			if inData {
				if line == ".\r\n" {
					inData = false
					say("250 queued")
				}
				continue
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"):
				say("250-fake\r\n250 AUTH PLAIN")
			case strings.HasPrefix(cmd, "AUTH"):
				say("235 ok")
			case strings.HasPrefix(cmd, "DATA"):
				inData = true
				say("354 go")
			case strings.HasPrefix(cmd, "QUIT"):
				say("221 bye")
				ch <- log.String()
				return
			default:
				say("250 ok")
			}
		}
		ch <- log.String()
	}()
	return ln.Addr().(*net.TCPAddr).Port, ch
}

func TestSendMail(t *testing.T) {
	port, done := fakeSMTP(t)
	s := SMTP{Host: "127.0.0.1", Port: port, Username: "me", Password: "pw", From: "GeoView <me@example.com>", To: "a@example.com, b@example.com"}
	err := sendMail(context.Background(), s, Message{Subject: "GeoView alert: Private, Clip", Body: "- [Private] Clip\n.\nend"})
	if err != nil {
		t.Fatal(err)
	}
	log := <-done
	for _, want := range []string{"MAIL FROM:<me@example.com>", "RCPT TO:<a@example.com>", "RCPT TO:<b@example.com>",
		"Subject: GeoView alert: Private, Clip", "- [Private] Clip\r\n..\r\nend"} {
		if !strings.Contains(log, want) {
			t.Errorf("transcript lacks %q:\n%s", want, log)
		}
	}
	// Off this machine, a server without STARTTLS is refused (password would go in clear).
	s.Host = "smtp.invalid"
	if err := sendMail(context.Background(), s, Message{}); err == nil {
		t.Error("sent to an unreachable host")
	}
}
