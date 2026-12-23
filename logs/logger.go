package logs

import (
	"context"
	"log/slog"
	"os"
	"path"
	"strings"
	"time"

	slogmulti "github.com/samber/slog-multi"
	slogjournal "github.com/systemd/slog-journal"
)

type Logger struct {
	*slog.Logger
}

const TheoryOfLogger = `
The local writer is enabled outside a systemd service cgroup; inside one,
records use the journal handler. Journal initialization is always attempted.
When it fails, the local writer must still receive records: it is created on
demand if needed, and the error is reported as a warning. Journal
initialization failure therefore never silently discards records.
`

func (Module) Logger(
	writer Writer,
	level Level,
) Logger {
	isSystemdService := false
	cgroupPath, err := getCgroupPath()
	if err == nil {
		isSystemdService = isSystemdServiceCgroup(cgroupPath)
	}
	return newLogger(writer, level, isSystemdService, func() (slog.Handler, error) {
		return slogjournal.NewHandler(&slogjournal.Options{
			ReplaceGroup: func(key string) string {
				return toJournalKey(key)
			},
			ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
				a.Key = toJournalKey(a.Key)
				return a
			},
		})
	})
}

func newLogger(
	writer Writer,
	level Level,
	isSystemdService bool,
	newJournalHandler func() (slog.Handler, error),
) Logger {
	var handlers []slog.Handler
	newTerminalHandler := func() slog.Handler {
		return slog.NewTextHandler(
			writer,
			&slog.HandlerOptions{
				Level: level.Level,
			},
		)
	}

	// local
	var terminalHandler slog.Handler
	if !isSystemdService {
		terminalHandler = newTerminalHandler()
		handlers = append(handlers, terminalHandler)
	}

	// systemd journal
	journalHandler, err := newJournalHandler()
	if err != nil {
		if terminalHandler == nil {
			terminalHandler = newTerminalHandler()
			handlers = append(handlers, terminalHandler)
		}
		record := slog.NewRecord(time.Now(), slog.LevelWarn, "new systemd journal handler", 0)
		record.Add("error", err)
		_ = terminalHandler.Handle(context.Background(), record)
	} else {
		handlers = append(handlers, journalHandler)
	}

	return Logger{slog.New(slogmulti.Fanout(handlers...))}
}

func toJournalKey(str string) string {
	str = strings.ToUpper(str)
	str = strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' ||
			r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, str)
	if str == "" || (str[0] >= '0' && str[0] <= '9') {
		return "_" + str
	}
	return str
}

func getCgroupPath() (string, error) {
	content, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	return parseCgroupPath(string(content)), nil
}

// parseCgroupPath selects the unified cgroup v2 path when present. On
// hybrid or v1 systems, the systemd controller path is more relevant than
// an unrelated controller; otherwise the first valid record is used.
func parseCgroupPath(content string) string {
	var firstPath, systemdPath string
	for _, line := range strings.Split(content, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "0" && parts[1] == "" {
			return parts[2]
		}
		if firstPath == "" {
			firstPath = parts[2]
		}
		if parts[1] == "name=systemd" {
			systemdPath = parts[2]
		}
	}
	if systemdPath != "" {
		return systemdPath
	}
	return firstPath
}

// isSystemdServiceCgroup reports whether cgroupPath names a systemd
// service or one of its descendants.
func isSystemdServiceCgroup(cgroupPath string) bool {
	for dir := cgroupPath; dir != "" && dir != "." && dir != "/"; dir = path.Dir(dir) {
		if strings.HasSuffix(dir, ".service") {
			return true
		}
	}
	return false
}
