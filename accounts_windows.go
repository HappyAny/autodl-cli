// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"golang.org/x/sys/windows"
	"golang.org/x/term"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unsafe"
)

type account struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	Secret  string   `json:"credential"`
}
type index struct {
	Active string    `json:"active"`
	Items  []account `json:"accounts"`
}

var labelOK = regexp.MustCompile(`^[\p{L}0-9][\p{L}0-9@._+\-]{0,127}$`)

func (d *index) find(name string) int {
	for i, x := range d.Items {
		if strings.EqualFold(x.Name, name) {
			return i
		}
		for _, v := range x.Aliases {
			if strings.EqualFold(v, name) {
				return i
			}
		}
	}
	return -1
}
func storePath() (string, error) {
	dir := os.Getenv("AUTODL_HOME")
	if dir == "" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return "", errors.New("没有 LOCALAPPDATA，请指定 AUTODL_HOME")
		}
		dir = filepath.Join(local, "autodl-cli")
	}
	if !filepath.IsAbs(dir) {
		return "", bad("AUTODL_HOME 应为绝对路径")
	}
	return filepath.Join(dir, "accounts.dat"), nil
}

func dpapi(src []byte, encrypt bool) ([]byte, error) {
	if len(src) == 0 || len(src) > 4<<20 {
		return nil, errors.New("账号文件大小异常")
	}
	input := windows.DataBlob{Size: uint32(len(src)), Data: &src[0]}
	var output windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	} else {
		err = windows.CryptUnprotectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	}
	if err != nil {
		return nil, fmt.Errorf("Windows DPAPI 处理账号数据失败：%w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
	view := unsafe.Slice(output.Data, int(output.Size))
	value := bytes.Clone(view)
	clear(view)
	return value, nil
}
func readIndex(path string) (index, error) {
	var d index
	data, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return d, nil
	}
	if e != nil {
		return d, e
	}
	plain, e := dpapi(data, false)
	if e != nil {
		return d, e
	}
	defer clear(plain)
	if json.Unmarshal(plain, &d) != nil {
		return d, errors.New("账号文件解析失败，已停止操作")
	}
	seen := map[string]bool{}
	for _, x := range d.Items {
		if !validToken(x.Secret) {
			return d, errors.New("凭据格式异常")
		}
		for _, n := range append([]string{x.Name}, x.Aliases...) {
			k := strings.ToLower(n)
			if !labelOK.MatchString(n) || seen[k] {
				return d, errors.New("账号索引有冲突")
			}
			seen[k] = true
		}
	}
	if d.Active != "" && d.find(d.Active) < 0 {
		return d, errors.New("账号选择无效")
	}
	return d, nil
}
func load() (index, error) {
	p, e := storePath()
	if e != nil {
		return index{}, e
	}
	return readIndex(p)
}

// The lock covers only local read-modify-write, never consent or HTTP.
func update(fn func(*index) error) error {
	path, e := storePath()
	if e != nil {
		return e
	}
	dir := filepath.Dir(path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	var ol windows.Overlapped
	h := windows.Handle(f.Fd())
	if e = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol); e != nil {
		return errors.New("账号文件正在更新，请稍后重试")
	}
	defer windows.UnlockFileEx(h, 0, 1, 0, &ol)
	data, e := readIndex(path)
	if e != nil {
		return e
	}
	if e = fn(&data); e != nil {
		return e
	}
	raw, e := json.Marshal(data)
	if e != nil {
		return e
	}
	defer clear(raw)
	encrypted, e := dpapi(raw, true)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(dir, ".accounts-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.Write(encrypted)
	if e == nil {
		e = tmp.Sync()
	}
	if err := tmp.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	old, e := windows.UTF16PtrFromString(tmp.Name())
	if e != nil {
		return e
	}
	dest, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(old, dest, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func validToken(v string) bool {
	if v == "" || len(v) > 16384 {
		return false
	}
	for _, b := range []byte(v) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}
func (a *app) authorize() error {
	if a.auth != "" {
		return nil
	}
	if env := os.Getenv("AUTODL_TOKEN"); env != "" && a.account == "" {
		if !validToken(env) {
			return errors.New("AUTODL_TOKEN 格式无效")
		}
		a.auth = env
		a.label = "AUTODL_TOKEN"
		return nil
	}
	d, e := load()
	if e != nil {
		return e
	}
	n := a.account
	if n == "" {
		n = d.Active
	}
	i := d.find(n)
	if i < 0 {
		if n == "" {
			return errors.New("未选择账号，请先运行 autodl login 或 autodl account switch")
		}
		return fmt.Errorf("找不到本地账号 %q，运行 autodl account list 查看", n)
	}
	a.auth = d.Items[i].Secret
	a.label = d.Items[i].Name
	return nil
}
func (a *app) tokenInput(stdin bool, from string) (string, error) {
	var raw []byte
	var e error
	if stdin && from != "" {
		return "", bad("--token-stdin 与 --from-config 只能选一个")
	}
	switch {
	case from != "":
		b, err := os.ReadFile(from)
		if err != nil {
			return "", err
		}
		defer clear(b)
		var old struct {
			Token string `json:"token"`
		}
		if json.Unmarshal(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf}), &old) != nil {
			return "", errors.New("旧配置文件无效")
		}
		raw = []byte(old.Token)
	case stdin:
		if isTerminal(a.in) {
			return "", bad("--token-stdin 只用于管道，交互输入请直接运行 autodl login")
		}
		raw, e = io.ReadAll(io.LimitReader(a.in, 16387))
	default:
		if !isTerminal(a.in) {
			return "", bad("请在终端运行 autodl login，或用 --token-stdin 从管道读取")
		}
		fmt.Fprint(a.errout, "AutoDL 控制台 → 账号 → 设置 → 开发者 Token\n输入 Token（不回显）> ")
		raw, e = term.ReadPassword(int(a.in.(*os.File).Fd()))
		fmt.Fprintln(a.errout)
	}
	if e != nil {
		return "", e
	}
	defer clear(raw)
	token := strings.TrimSpace(string(raw))
	if !validToken(token) {
		return "", bad("开发者 Token 为空或格式不正确")
	}
	return token, nil
}
func (a *app) loginCommand(use string, aliases []string) *cobra.Command {
	var stdin, replace bool
	var from string
	c := command(use, "验证并加密保存 Token，可选邮箱标签或名称", aliases, 0, 1, func(args []string) error {
		if a.account != "" {
			return bad("登录请写 autodl login [账号名]，不要同时传 --account")
		}
		n := ""
		if len(args) > 0 {
			n = args[0]
			if !labelOK.MatchString(n) {
				return bad("请输入邮箱或简短的本地账号名")
			}
		}
		if replace && n == "" {
			return bad("--replace 必须指定要更新的本地账号名")
		}
		token, e := a.tokenInput(stdin, from)
		if e != nil {
			return e
		}
		a.auth = token
		var resp struct {
			Rows json.RawMessage `json:"list"`
		}
		if e = a.request(a.ctx, "POST", prefix+"list", Params{"page_index": 1, "page_size": 1}, &resp); e != nil {
			return e
		}
		if len(resp.Rows) == 0 || (!bytes.Equal(resp.Rows, []byte("null")) && resp.Rows[0] != '[') {
			return errors.New("未收到有效的实例列表，未保存 Token")
		}
		e = update(func(d *index) error {
			old := d.find(n)
			if replace && old < 0 {
				return bad("指定的账号不存在")
			}
			for i, x := range d.Items {
				if x.Secret == token {
					if n != "" && old != i {
						return bad("此 Token 已保存为 %s，如需别名请用 account alias", x.Name)
					}
					n = x.Name
					d.Active = n
					return nil
				}
			}
			if old >= 0 {
				if !replace {
					return bad("该名称已有其他凭据，更新需显式加 --replace")
				}
				d.Items[old].Secret = token
				n = d.Items[old].Name
			} else {
				if n == "" {
					n = "default"
					for j := 2; d.find(n) >= 0; j++ {
						n = fmt.Sprintf("account-%d", j)
					}
				}
				d.Items = append(d.Items, account{Name: n, Secret: token})
			}
			d.Active = n
			return nil
		})
		if e != nil {
			return e
		}
		return a.print(Params{"active": n}, "凭据已验证并保存在本机，已选中 "+n+"。")
	})
	c.Flags().BoolVar(&stdin, "token-stdin", false, "从管道读取 Token")
	c.Flags().StringVar(&from, "from-config", "", "从指定的旧配置 JSON 仅读取 token，验证后加密保存")
	c.Flags().BoolVar(&replace, "replace", false, "明确替换指定账号的旧凭据")
	return c
}
func (a *app) accountCommands() []*cobra.Command {
	list := func(_ []string) error {
		d, e := load()
		if e != nil {
			return e
		}
		var rows [][]string
		safe := []Params{}
		env := a.account == "" && os.Getenv("AUTODL_TOKEN") != ""
		selected := d.Active
		if a.account != "" {
			i := d.find(a.account)
			if i < 0 {
				return bad("未知账号")
			}
			selected = d.Items[i].Name
		}
		for _, x := range d.Items {
			active := !env && x.Name == selected
			tag := " "
			if active {
				tag = "*"
			}
			rows = append(rows, []string{tag, x.Name, strings.Join(x.Aliases, ", ")})
			safe = append(safe, Params{"name": x.Name, "aliases": x.Aliases, "selected": active})
		}
		s := table([]string{"", "本地名称", "别名"}, rows)
		if len(rows) == 0 {
			s = "尚未添加账号。运行 autodl login 即可登录。"
		}
		if env {
			s += "\n当前使用临时 AUTODL_TOKEN，--account 可指定已保存账号。"
		}
		return a.print(Params{"accounts": safe, "environment": env}, s)
	}
	group := command("account", "管理本地账号、别名和默认选择", nil, 0, 0, list)
	group.AddCommand(a.loginCommand("add [名称]", []string{"login"}), command("list", "列出已保存账号", []string{"ls"}, 0, 0, list),
		command("current", "显示本次会使用的账号", nil, 0, 0, func([]string) error {
			if e := a.authorize(); e != nil {
				return e
			}
			return a.print(Params{"name": a.label}, a.label)
		}),
		command("switch <账号>", "切换默认账号", []string{"use"}, 1, 1, func(v []string) error {
			n := v[0]
			e := update(func(d *index) error {
				i := d.find(n)
				if i < 0 {
					return bad("未找到账号 %q", n)
				}
				n = d.Items[i].Name
				d.Active = n
				return nil
			})
			if e != nil {
				return e
			}
			msg := "已选择 " + n
			if os.Getenv("AUTODL_TOKEN") != "" {
				msg += "。当前环境变量 AUTODL_TOKEN 仍优先，指定 --account 可覆盖。"
			}
			return a.print(Params{"active": n}, msg)
		}),
		command("alias <账号> <新别名>", "给账号增加一个本地别名", nil, 2, 2, func(v []string) error {
			if !labelOK.MatchString(v[1]) {
				return bad("别名格式无效")
			}
			e := update(func(d *index) error {
				i := d.find(v[0])
				if i < 0 {
					return bad("找不到账号")
				}
				if d.find(v[1]) >= 0 {
					return bad("别名已被使用")
				}
				d.Items[i].Aliases = append(d.Items[i].Aliases, v[1])
				return nil
			})
			if e != nil {
				return e
			}
			return a.print(Params{"account": v[0], "alias": v[1]}, "已添加别名 "+v[1])
		}))
	var yes bool
	logout := command("logout [账号]", "仅移除本机保存的指定账号凭据", nil, 0, 1, func(v []string) error {
		name := a.account
		if len(v) > 0 {
			if name != "" {
				return bad("请只指定一次账号")
			}
			name = v[0]
		}
		d, e := load()
		if e != nil {
			return e
		}
		if name == "" {
			if os.Getenv("AUTODL_TOKEN") != "" {
				return bad("环境变量凭据请从当前终端移除")
			}
			name = d.Active
		}
		i := d.find(name)
		if i < 0 {
			return bad("该账号没有本地凭据")
		}
		x := d.Items[i]
		if e = a.confirm(yes, "从本机移除 "+x.Name+" 的凭据与别名，不改变远端实例。", ""); e != nil {
			return e
		}
		e = update(func(now *index) error {
			j := now.find(x.Name)
			if j < 0 || now.Items[j].Secret != x.Secret {
				return errors.New("账号已改变，请重试")
			}
			now.Items = slices.Delete(now.Items, j, j+1)
			if now.Active == x.Name {
				now.Active = ""
			}
			return nil
		})
		if e != nil {
			return e
		}
		return a.print(Params{"removed": x.Name}, "已移除 "+x.Name+" 的本地凭据。")
	})
	logout.Flags().BoolVarP(&yes, "yes", "y", false, "确认移除本地凭据")
	return []*cobra.Command{group, a.loginCommand("login [名称]", nil), logout}
}
