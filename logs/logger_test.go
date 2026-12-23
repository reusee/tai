package logs

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"
)

func TestParseCgroupPath(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "cgroup v2 trailing newline",
			content: "0::/user.slice\n",
			want:    "/user.slice",
		},
		{
			name:    "cgroup v1 multiple lines",
			content: "1:cpu,cpuacct:/docker/abc\n2:memory:/docker/abc\n",
			want:    "/docker/abc",
		},
		{
			name:    "cgroup v2 followed by v1",
			content: "0::/user.slice\n1:name=systemd:/other\n",
			want:    "/user.slice",
		},
		{
			name:    "cgroup v2 after v1",
			content: "1:name=systemd:/other\n0::/user.slice\n",
			want:    "/user.slice",
		},
		{
			name:    "systemd controller after another v1 controller",
			content: "1:cpu:/docker/abc\n2:name=systemd:/system.slice/tai.service\n",
			want:    "/system.slice/tai.service",
		},
		{
			name:    "empty input",
			content: "",
			want:    "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseCgroupPath(tt.content); got != tt.want {
				t.Fatalf("parseCgroupPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsSystemdServiceCgroup(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{name: "direct service", path: "/system.slice/tai.service", want: true},
		{name: "service descendant", path: "/system.slice/tai.service/work", want: true},
		{name: "session scope", path: "/user.slice/user-1000.slice/session-1.scope", want: false},
		{name: "container", path: "/docker/abc", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isSystemdServiceCgroup(tt.path); got != tt.want {
				t.Fatalf("isSystemdServiceCgroup(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestToJournalKey(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "letters", in: "message", want: "MESSAGE"},
		{name: "leading digit", in: "9lives", want: "_9LIVES"},
		{name: "empty", in: "", want: "_"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := toJournalKey(tt.in); got != tt.want {
				t.Fatalf("toJournalKey(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestNewLoggerJournalFailureFallsBackToWriter(t *testing.T) {
	var output bytes.Buffer
	logger := newLogger(&output, Level{Level: slog.LevelInfo}, true, func() (slog.Handler, error) {
		return nil, errors.New("journal unavailable")
	})
	logger.Info("still logged")
	if !bytes.Contains(output.Bytes(), []byte("still logged")) {
		t.Fatalf("log output %q does not contain the message", output.String())
	}
}
