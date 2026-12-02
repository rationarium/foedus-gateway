package web

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rationarium/foedus-gateway/internal/account"
)

// LogsKept is how many daily access-log files stay in the log directory.
const LogsKept = 14

const (
	logPrefix = "access-"
	logSuffix = ".log"
)

// AccessLog writes one line per request to a daily file in a directory:
// time, method, path (no query), status, duration, user id. No bodies.
type AccessLog struct {
	dir string
	now func() time.Time

	mu   sync.Mutex
	day  string
	file *os.File
}

// NewAccessLog returns an AccessLog writing under dir. A nil now uses the wall
// clock.
func NewAccessLog(dir string, now func() time.Time) *AccessLog {
	if now == nil {
		now = time.Now
	}
	return &AccessLog{dir: dir, now: now}
}

func (l *AccessLog) write(line string, t time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	day := t.UTC().Format("2006-01-02")
	if l.file == nil || l.day != day {
		if err := l.rotate(day); err != nil {
			log.Printf("access log: %v", err)
			return
		}
	}
	if _, err := l.file.WriteString(line + "\n"); err != nil {
		log.Printf("access log: %v", err)
	}
}

func (l *AccessLog) rotate(day string) error {
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(l.dir, logPrefix+day+logSuffix), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	l.file, l.day = f, day
	names, err := filepath.Glob(filepath.Join(l.dir, logPrefix+"*"+logSuffix))
	if err != nil {
		return err
	}
	sort.Strings(names)
	for len(names) > LogsKept {
		os.Remove(names[0])
		names = names[1:]
	}
	return nil
}

// Handler logs each request next serves. Place it inside the account
// middleware so the signed-in user is known.
func (l *AccessLog) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := l.now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		user := "-"
		if u, ok := account.UserFromContext(r.Context()); ok {
			user = fmt.Sprint(u.ID)
		}
		end := l.now()
		l.write(fmt.Sprintf("%s %s %s %d %dms user=%s",
			end.UTC().Format(time.RFC3339), r.Method, cleanPath(r.URL.Path), sw.status,
			end.Sub(start).Milliseconds(), user), end)
	})
}

// cleanPath keeps a path on one line.
func cleanPath(p string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return '_'
		}
		return r
	}, p)
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusWriter) WriteHeader(code int) {
	if !s.wrote {
		s.status, s.wrote = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	s.wrote = true
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
