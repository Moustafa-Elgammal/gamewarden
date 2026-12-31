// Package redistest is a tiny Redis stand-in for tests of the connection settings. It knows AUTH,
// PING and INFO.
package redistest

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
)

// Server is what the stand-in accepts and answers.
type Server struct {
	User, Pass string // both empty: no sign-in needed
	// Info holds the answer to INFO <section>, by section. A section that is not there is refused,
	// like for an ACL user that may not run INFO.
	Info map[string]string
	// RESP3 answers HELLO like Redis 6 and later. Without it HELLO is an unknown command.
	RESP3 bool
	// Extra follows the answer to PING, like from a server that says more than it was asked.
	Extra string
	Seen  func(command string) // called with every command name, lower case. May be nil
}

// Serve answers on ln until it is closed.
func (s Server) Serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = c.Close() }()
			r, authed := bufio.NewReader(c), s.User == "" && s.Pass == ""
			for {
				cmd, err := readCommand(r)
				if err != nil {
					return
				}
				name := strings.ToLower(cmd[0])
				if s.Seen != nil {
					s.Seen(name)
				}
				reply := "+OK"
				switch {
				case name == "hello" && s.RESP3:
					// HELLO 3 AUTH user password
					authed = authed || len(cmd) >= 5 && cmd[3] == s.User && cmd[4] == s.Pass
					reply = "%1\r\n$5\r\nproto\r\n:3"
					if !authed {
						reply = "-WRONGPASS invalid username-password pair or user is disabled."
					}
				case name == "hello":
					reply = "-ERR unknown command 'HELLO'" // an old server: the client falls back to AUTH
				case name == "auth":
					authed = len(cmd) == 3 && cmd[1] == s.User && cmd[2] == s.Pass
					if !authed {
						reply = "-WRONGPASS invalid username-password pair or user is disabled."
					}
				case !authed:
					reply = "-NOAUTH Authentication required."
				case name == "ping":
					reply = "+PONG"
					if s.Extra != "" {
						reply += "\r\n" + s.Extra
					}
				case name == "info" && len(cmd) == 2 && s.Info[cmd[1]] != "":
					reply = fmt.Sprintf("$%d\r\n%s", len(s.Info[cmd[1]]), s.Info[cmd[1]])
				case name == "info":
					reply = "-NOPERM this user has no permissions to run the 'info' command"
				}
				if _, err := fmt.Fprintf(c, "%s\r\n", reply); err != nil {
					return
				}
			}
		}()
	}
}

// readCommand reads one RESP array of bulk strings.
func readCommand(r *bufio.Reader) ([]string, error) {
	number := func() (int, error) {
		line, err := r.ReadString('\n')
		if err != nil || len(line) < 2 {
			return 0, io.ErrUnexpectedEOF
		}
		return strconv.Atoi(strings.TrimSpace(line[1:]))
	}
	n, err := number()
	if err != nil || n < 1 {
		return nil, io.ErrUnexpectedEOF
	}
	out := make([]string, n)
	for i := range out {
		size, err := number()
		if err != nil {
			return nil, err
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		out[i] = string(buf[:size])
	}
	return out, nil
}
