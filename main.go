// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"
	"unicode"
)

const version = "0.1.0"

type app struct {
	ctx         context.Context
	in          io.Reader
	out, errout io.Writer
	client      *http.Client
	account     string
	json        bool
	timeout     time.Duration
	auth, label string
}
type usageError struct{ error }

func bad(s string, args ...any) error { return usageError{fmt.Errorf(s, args...)} }
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	rc := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, nil)
	cancel()
	os.Exit(rc)
}
func run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, transport http.RoundTripper) int {
	a := &app{ctx: ctx, in: in, out: out, errout: errOut, client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	root := a.commands()
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(errOut)
	root.SetArgs(args)
	_, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	if ctx.Err() != nil {
		fmt.Fprintln(errOut, "已取消。已提交的远程操作不会自动撤销。")
		return 130
	}
	var remote *exec.ExitError
	if errors.As(err, &remote) {
		return remote.ExitCode()
	}
	var usage usageError
	rc := 1
	if errors.As(err, &usage) || strings.HasPrefix(err.Error(), "unknown command") {
		rc = 2
	}
	message := singleLine(err.Error())
	if a.auth != "" {
		message = strings.ReplaceAll(message, a.auth, "***")
	}
	if a.json {
		_ = json.NewEncoder(errOut).Encode(map[string]any{"error": message, "exit_code": rc})
	} else {
		fmt.Fprintln(errOut, "autodl ·", message)
	}
	return rc
}
func command(use, short string, aliases []string, min, max int, fn func([]string) error) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Aliases: aliases, Args: func(c *cobra.Command, args []string) error {
		if len(args) < min || (max >= 0 && len(args) > max) {
			return bad("用法  %s", c.UseLine())
		}
		return nil
	}, RunE: func(c *cobra.Command, args []string) error { return fn(args) }}
}
func (a *app) commands() *cobra.Command {
	root := &cobra.Command{Use: "autodl", Short: "管理 AutoDL 容器实例 Pro", Version: version, SilenceErrors: true, SilenceUsage: true,
		Long:    "AutoDL CLI  ·  容器实例 Pro 管理\n\n首次使用请运行 autodl login，按提示输入开发者 Token。\n可用完整 ID 或唯一的实例备注名。实例和镜像写操作支持 --dry-run 离线预览。",
		Example: "  autodl login\n  autodl list\n  autodl status 训练机\n  autodl start 训练机 --wait\n  autodl ssh 训练机\n  autodl stop 训练机 --wait\n  autodl new --gpu 5090 --image image-xxx --cuda 12.1 --dry-run",
		PersistentPreRunE: func(c *cobra.Command, args []string) error {
			if a.timeout <= 0 || a.timeout > 10*time.Minute {
				return bad("--timeout 应大于零且不超过 10m")
			}
			a.client.Timeout = a.timeout
			return nil
		}}
	root.SetFlagErrorFunc(func(_ *cobra.Command, e error) error { return bad("参数错误：%s", e) })
	root.SetVersionTemplate("autodl {{.Version}}\n")
	f := root.PersistentFlags()
	f.StringVarP(&a.account, "account", "a", "", "只为本次命令选择账号名、邮箱标签或别名")
	f.BoolVar(&a.json, "json", false, "输出 JSON，方便脚本调用")
	f.DurationVar(&a.timeout, "timeout", 30*time.Second, "单次 API 请求超时，例如 15s")
	root.AddGroup(&cobra.Group{ID: "instance", Title: "实例管理"}, &cobra.Group{ID: "connect", Title: "连接和传输"}, &cobra.Group{ID: "resources", Title: "规格、镜像和账户"}, &cobra.Group{ID: "local", Title: "本地工具"})
	add := func(id string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = id
			root.AddCommand(c)
		}
	}
	add("instance", a.instanceCommands()...)
	add("connect", a.connectionCommands()...)
	add("resources", a.resourceCommands()...)
	add("local", a.accountCommands()...)
	add("local", command("version", "查看本机版本", nil, 0, 0, func([]string) error { return a.print(map[string]string{"version": version}, "autodl "+version) }))
	root.SetHelpCommandGroupID("local")
	root.SetCompletionCommandGroupID("local")
	root.SetHelpFunc(func(c *cobra.Command, _ []string) {
		c.InitDefaultHelpFlag()
		c.InitDefaultVersionFlag()
		for _, child := range c.Commands() {
			switch child.Name() {
			case "help":
				child.Short = "查看命令帮助"
			case "completion":
				child.Short = "生成终端自动补全脚本"
			}
		}
		for key, msg := range map[string]string{"help": "查看帮助", "version": "显示版本"} {
			if f := c.Flags().Lookup(key); f != nil {
				f.Usage = msg
			}
		}
		heading := c.Long
		if heading == "" {
			heading = c.Short
		}
		guide := strings.NewReplacer(
			"Usage:", "用法", "Available Commands:", "子命令", "Aliases:", "别名",
			"Examples:", "示例", "Global Flags:", "通用选项", "Flags:", "选项",
			"Additional Commands:", "其他命令", "[flags]", "[选项]", "[command]", "<子命令>",
			"Use \""+c.CommandPath()+" [command] --help\" for more information about a command.", "运行 "+c.CommandPath()+" <子命令> --help 查看详细用法。",
		)
		fmt.Fprintf(c.OutOrStdout(), "%s\n\n%s", heading, guide.Replace(c.UsageString()))
	})
	return root
}

func singleLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
}
func (a *app) print(data any, human string) error {
	if a.json {
		enc := json.NewEncoder(a.out)
		enc.SetEscapeHTML(false)
		return enc.Encode(data)
	}
	_, e := fmt.Fprintln(a.out, strings.TrimRight(human, "\n"))
	return e
}
func width(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x2e80 && r < 0xffef || r >= 0x1f300 {
			n++
		}
		n++
	}
	return n
}
func table(header []string, rows [][]string) string {
	if len(rows) == 0 {
		return "暂无记录。"
	}
	lines := append([][]string{header}, rows...)
	widths := make([]int, len(header))
	for _, line := range lines {
		for i, field := range line {
			line[i] = singleLine(field)
			widths[i] = max(widths[i], width(line[i]))
		}
	}
	var b strings.Builder
	for _, line := range lines {
		for i, s := range line {
			b.WriteString(s)
			if i < len(line)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-width(s)+2))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
func isTerminal(in io.Reader) bool { f, ok := in.(*os.File); return ok && term.IsTerminal(int(f.Fd())) }
func (a *app) confirm(yes bool, desc, exact string) error {
	if exact == "" && yes {
		return nil
	}
	if !isTerminal(a.in) || a.json {
		if exact != "" {
			return bad("释放不可撤销，必须加 --confirm %s", exact)
		}
		return bad("未提交。确认执行请加 --yes")
	}
	fmt.Fprintln(a.errout, singleLine(desc))
	if exact != "" {
		fmt.Fprintf(a.errout, "输入完整实例 ID %s 确认释放 > ", exact)
	} else {
		fmt.Fprint(a.errout, "确定执行？[y/N] ")
	}
	reply, err := bufio.NewReader(a.in).ReadString('\n')
	reply = strings.TrimSpace(reply)
	if err == nil && ((exact != "" && reply == exact) || (exact == "" && (strings.EqualFold(reply, "y") || strings.EqualFold(reply, "yes")))) {
		return nil
	}
	return bad("已取消，未发送修改请求。")
}
