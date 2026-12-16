// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"golang.org/x/sys/windows"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type metrics struct {
	CPU      float64 `json:"cpu_usage_percent"`
	Mem      float64 `json:"mem_usage_percent"`
	Used     int64   `json:"mem_usage"`
	Max      int64   `json:"mem_limit"`
	DiskUsed int64   `json:"root_fs_used_size"`
	DiskMax  int64   `json:"root_fs_total_size"`
	DataUsed int64   `json:"data_disk_used_size"`
	DataMax  int64   `json:"data_disk_total_size"`
	Valid    bool    `json:"valid"`
	At       string  `json:"valid_at"`
}

// Only explicitly selected fields may appear in the public snapshot.
type details struct {
	ID          string   `json:"uuid"`
	Region      string   `json:"region_sign"`
	GPU         string   `json:"snapshot_gpu_alias_name"`
	Info        *metrics `json:"usage_info,omitempty"`
	Host        string   `json:"proxy_host,omitempty"`
	Port        int      `json:"ssh_port,omitempty"`
	Jupyter     string   `json:"jupyter_domain,omitempty"`
	TensorBoard string   `json:"service_6006_domain,omitempty"`
	Service     string   `json:"service_6008_domain,omitempty"`
	Price       int64    `json:"payg_price,omitempty"`
}
type snapshot struct {
	details
	token string
}

var hostname = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+autodl\.com$`)

func cleanDomain(s string) string {
	host, port, hasPort := strings.Cut(s, ":")
	if !hostname.MatchString(host) {
		return ""
	}
	if hasPort {
		p, e := strconv.Atoi(port)
		if e != nil || p < 1 || p > 65535 || strconv.Itoa(p) != port {
			return ""
		}
	}
	return s
}
func (a *app) snapshot(name string) (snapshot, error) {
	id, e := a.resolve(name)
	if e != nil {
		return snapshot{}, e
	}
	var wire struct {
		details
		Token string `json:"jupyter_token"`
	}
	if e = a.request(a.ctx, "GET", prefix+"snapshot", Params{"instance_uuid": id}, &wire); e != nil {
		return snapshot{}, e
	}
	s := snapshot{details: wire.details, token: wire.Token}
	s.ID = id
	if !hostname.MatchString(s.Host) || s.Port < 1 || s.Port > 65535 {
		s.Host = ""
		s.Port = 0
	}
	s.Jupyter = cleanDomain(s.Jupyter)
	s.TensorBoard = cleanDomain(s.TensorBoard)
	s.Service = cleanDomain(s.Service)
	return s, nil
}
func (s snapshot) sshCommand() string {
	if s.Host == "" {
		return ""
	}
	return fmt.Sprintf("ssh -p %d root@%s", s.Port, s.Host)
}
func (s snapshot) display() string {
	lines := [][]string{{"实例", s.ID}, {"GPU", s.GPU}, {"区域", s.Region}}
	if u := s.Info; u != nil && u.Valid {
		lines = append(lines, []string{"CPU", fmt.Sprintf("%.1f%%", u.CPU)}, []string{"内存", fmt.Sprintf("%.1f%%  %s / %s", u.Mem, sizeText(u.Used), sizeText(u.Max))}, []string{"系统盘", sizeText(u.DiskUsed) + " / " + sizeText(u.DiskMax)}, []string{"数据盘", sizeText(u.DataUsed) + " / " + sizeText(u.DataMax)}, []string{"采样时间", u.At})
	} else {
		lines = append(lines, []string{"资源用量", "暂无有效采样"})
	}
	if s.Host != "" {
		lines = append(lines, []string{"SSH", s.sshCommand()})
	}
	if s.Jupyter != "" {
		lines = append(lines, []string{"JupyterLab", "https://" + s.Jupyter + "/lab"})
	}
	if s.TensorBoard != "" {
		lines = append(lines, []string{"服务 6006", s.TensorBoard})
	}
	if s.Service != "" {
		lines = append(lines, []string{"服务 6008", s.Service})
	}
	return table([]string{"项目", "当前值"}, lines)
}
func shellArg(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
func (a *app) openSSH(program string, args []string) error {
	path, e := exec.LookPath(program)
	if e != nil {
		return fmt.Errorf("未找到 %s，请安装 Windows OpenSSH 客户端", program)
	}
	proc := exec.CommandContext(a.ctx, path, args...)
	proc.Stdin = a.in
	proc.Stdout = a.out
	proc.Stderr = a.errout
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "AUTODL_TOKEN=") {
			proc.Env = append(proc.Env, kv)
		}
	}
	return proc.Run()
}

var remotePath = regexp.MustCompile(`^/[\p{L}\p{N}._/-]*$`)

func (a *app) connectionCommands() []*cobra.Command {
	var printOnly, open bool
	ssh := command("ssh <实例>", "使用系统 OpenSSH 登录，--print 仅显示连接命令", nil, 1, 1, func(args []string) error {
		s, e := a.snapshot(args[0])
		if e != nil {
			return e
		}
		if s.Host == "" {
			return errors.New("SSH 地址尚不可用，请检查实例是否已运行")
		}
		if printOnly || a.json {
			return a.print(Params{"uuid": s.ID, "host": s.Host, "port": s.Port, "command": s.sshCommand()}, s.sshCommand())
		}
		return a.openSSH("ssh.exe", []string{"-p", strconv.Itoa(s.Port), "root@" + s.Host})
	})
	ssh.Flags().BoolVar(&printOnly, "print", false, "仅输出连接命令")
	jp := command("jupyter <实例>", "显示不带令牌的 JupyterLab 地址，可选 --open", []string{"url"}, 1, 1, func(args []string) error {
		s, e := a.snapshot(args[0])
		if e != nil {
			return e
		}
		if s.Jupyter == "" {
			return errors.New("没有可用的 AutoDL JupyterLab 地址")
		}
		public := "https://" + s.Jupyter + "/lab"
		if open {
			dest := public
			if s.token != "" {
				dest += "?token=" + url.QueryEscape(s.token)
			}
			ptr, e := windows.UTF16PtrFromString(dest)
			if e != nil {
				return errors.New("Jupyter 地址无效")
			}
			if e = windows.ShellExecute(0, nil, ptr, nil, nil, windows.SW_SHOWNORMAL); e != nil {
				return errors.New("浏览器启动失败")
			}
		}
		return a.print(Params{"uuid": s.ID, "url": public, "opened": open}, public)
	})
	jp.Flags().BoolVar(&open, "open", false, "在默认浏览器打开，授权链接可能保存在浏览器历史中")
	run := command("exec <实例> -- <程序> [参数...]", "通过 SSH 执行命令并传回退出码", nil, 2, -1, func(args []string) error {
		if a.json {
			return bad("exec 透传远端输出，请移除 --json")
		}
		s, e := a.snapshot(args[0])
		if e != nil {
			return e
		}
		if s.Host == "" {
			return errors.New("未获取到有效 SSH 地址")
		}
		remote := make([]string, 0, len(args)-1)
		for _, item := range args[1:] {
			remote = append(remote, shellArg(item))
		}
		return a.openSSH("ssh.exe", []string{"-p", strconv.Itoa(s.Port), "root@" + s.Host, strings.Join(remote, " ")})
	})
	run.Example = "  autodl exec 训练机 -- nvidia-smi\n  autodl exec 训练机 -- python /root/train.py --epochs 3"
	return []*cobra.Command{ssh, jp, run, a.copyCommand(true), a.copyCommand(false)}
}
func (a *app) copyCommand(upload bool) *cobra.Command {
	use, desc := "download <实例> <远端路径> <本地路径>", "从实例下载文件，可能覆盖目标"
	if upload {
		use = "upload <实例> <本地路径> <远端路径>"
		desc = "上传文件到实例，可能覆盖目标"
	}
	var recursive bool
	c := command(use, desc, nil, 3, 3, func(v []string) error {
		if a.json {
			return bad("传输命令请移除 --json")
		}
		local, remote := v[1], v[2]
		if !upload {
			local, remote = remote, local
		}
		if !remotePath.MatchString(remote) {
			return bad("远端路径请使用绝对路径，只含字母、数字、汉字、斜杠、点、横线和下划线")
		}
		if local == "" {
			return bad("本地路径不能为空")
		}
		local, e := filepath.Abs(local)
		if e != nil {
			return e
		}
		if upload {
			if _, e = os.Stat(local); e != nil {
				return e
			}
		}
		s, e := a.snapshot(v[0])
		if e != nil {
			return e
		}
		if s.Host == "" {
			return errors.New("未获取到有效 SSH 地址")
		}
		opts := []string{"-P", strconv.Itoa(s.Port)}
		if recursive {
			opts = append(opts, "-r")
		}
		origin, dest := local, "root@"+s.Host+":"+remote
		if !upload {
			origin, dest = dest, origin
		}
		return a.openSSH("scp.exe", append(opts, origin, dest))
	})
	c.Flags().BoolVarP(&recursive, "recursive", "r", false, "递归传输目录")
	return c
}
