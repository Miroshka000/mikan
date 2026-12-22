package proxy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"mikan/internal/egress"
)

func (s *Server) policyPath() string { return filepath.Join(s.o.PolicyDir, egress.PolicyFile) }

// poll takes the policy's file when it is another one than it was, and ends the tunnels nobody has
// said a word in for egress.IdleTimeout.
func (s *Server) poll(now time.Time) {
	if file := s.stat(); !sameFile(file, s.read) {
		s.load(file, now)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for t := range s.tunnels {
		if now.Sub(time.Unix(0, t.last.Load())) >= egress.IdleTimeout {
			t.cut(nil)
		}
	}
}

// stat is the policy's file as it is now; nil: there is none to be seen.
func (s *Server) stat() os.FileInfo {
	file, err := os.Stat(s.policyPath())
	if err != nil {
		return nil // load says what is wrong
	}
	return file
}

// sameFile: b is the file a, unchanged. The panel puts a new one in its place each time.
func sameFile(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// load puts the policy of the file in force, whose look before the reading file is, and ends the
// tunnels it does not let out any more. Without a file, or with one that is not wholly right,
// there is no policy, and nothing goes out.
func (s *Server) load(file os.FileInfo, now time.Time) {
	p, err := egress.Load(s.policyPath(), s.o.Subnet)
	if _, unread := errors.AsType[*fs.PathError](err); unread {
		file = nil // another try may read it as it is
	}
	s.read = file
	// First what the panel has counted: after a restart the meter starts the day from there.
	for _, in := range p.Installs() {
		s.meter.Raise(in.IID, in.Budget)
	}
	s.policy.Store(p)
	s.judgeAll(now)
	s.health.policy(p.Seq(), err)
}

// judgeAll cuts off the tunnels that break a rule of the policy in force.
func (s *Server) judgeAll(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for t := range s.tunnels {
		if code := s.judge(t, now); code != egress.CodeOK {
			t.cut(cutOff(code))
		}
	}
}
