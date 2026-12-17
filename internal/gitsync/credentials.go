package gitsync

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Credentials struct {
	Username string `json:"username,omitempty"`
	Token    string `json:"token,omitempty"`
}

func (c Credentials) Validate() error {
	// Git's credential protocol uses one line per field; Basic auth separates
	// the username from the password with a colon.
	if len(c.Username) > 256 || len(c.Token) > 4096 || strings.ContainsAny(c.Username, ":\x00\r\n") || strings.ContainsAny(c.Token, "\x00\r\n") {
		return errors.New("无效的 Git 凭据")
	}
	return nil
}

func (c Credentials) username() string {
	if c.Username == "" {
		return "x-access-token"
	}
	return c.Username
}

// Let Git answer an HTTPS challenge even when it ignores GIT_CONFIG_COUNT.
// The command line contains only variable names. Never store or erase credentials.
const githubHelper = `credential.https://github.com.helper=!f() { if test "$1" = get; then printf 'username=%s\npassword=%s\n' "$OBBLOG_GIT_USER" "$OBBLOG_GIT_TOKEN"; fi; }; f`

func (c Credentials) command(ctx context.Context, options []string, args ...string) *exec.Cmd {
	env := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_TRACE") && !strings.HasPrefix(entry, "GIT_CURL_VERBOSE=") && !strings.HasPrefix(entry, "OBBLOG_GIT_") {
			env = append(env, entry)
		}
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes -oConnectTimeout=10")
	// Anonymous installation must not use a server account's credential store.
	if args[0] == "clone" || c.Token != "" {
		options = append(options, "-c", "credential.helper=")
	}
	if c.Token != "" {
		options = append(options, "-c", githubHelper)
		env = append(env, "OBBLOG_GIT_USER="+c.username(), "OBBLOG_GIT_TOKEN="+c.Token)
	}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	return cmd
}

func GitHubURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("请填写不含密码的 GitHub HTTPS 仓库地址，如 https://github.com/用户名/仓库.git")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return "", errors.New("GitHub 地址必须包含用户名和仓库名")
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, " \\\t\n\r%") {
			return "", errors.New("无效的 GitHub 仓库路径")
		}
	}
	u.Path = "/" + strings.Join(parts, "/")
	u.RawPath = ""
	return u.String(), nil
}

func Clone(ctx context.Context, remote, branch, destination string, credentials Credentials) error {
	if err := credentials.Validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if branch != "" {
		cmd := Credentials{}.command(ctx, nil, "check-ref-format", "--branch", branch)
		var stderr diagnosticBuffer
		cmd.Stderr = &stderr
		if strings.HasPrefix(branch, "-") {
			return errors.New("无效的 Git 分支名称")
		}
		if err := cmd.Run(); err != nil {
			credentials.reportFailure(ctx, "check-ref-format", err, stderr)
			return errors.New("无效的 Git 分支名称")
		}
	}
	args := []string{"clone", "--no-tags"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, "--", remote, destination)
	cmd := credentials.command(ctx, []string{"-c", "core.hooksPath=/dev/null"}, args...)
	var stderr diagnosticBuffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		credentials.reportFailure(ctx, "clone", err, stderr)
		return errors.New("克隆失败：请检查仓库地址、分支、网络及 Token 权限（私有库需 Contents 权限）")
	}
	return nil
}
