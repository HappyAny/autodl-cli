// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"regexp"
	"strings"
	"time"
)

func stopped(s string) bool { return s == "shutdown" || s == "stopped" }
func (a *app) await(id, want string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, timeout)
	defer cancel()
	last := ""
	for {
		state, e := a.status(ctx, id)
		if ctx.Err() != nil {
			break
		}
		if e != nil {
			return "", fmt.Errorf("%s 查询状态失败：%w", id, e)
		}
		if state == want || (want == "stopped" && stopped(state)) {
			return state, nil
		}
		if state == "released" || state == "deleted" || state == "failed" || state == "error" || state == "destroyed" {
			return "", fmt.Errorf("%s 状态为 %s，未到达 %s", id, state, want)
		}
		if state != last && !a.json {
			fmt.Fprintf(a.errout, "%s  %s → 等待 %s\n", id, state, want)
		}
		last = state
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			continue
		}
		break
	}
	return "", fmt.Errorf("%s 等待 %s 超时，未撤销操作，请执行 autodl status %s", id, want, id)
}
func (a *app) instanceCommands() []*cobra.Command {
	var page, size int
	var filter string
	list := command("list", "列出实例，自动翻页", []string{"ls", "sessions", "instances"}, 0, 0, func([]string) error {
		all, err := pages[instance](a, "list", page, size)
		if err != nil {
			return err
		}
		items := []instance{}
		var rows [][]string
		for _, v := range all {
			if filter != "" && !strings.EqualFold(filter, v.State) && !(filter == "stopped" && stopped(v.State)) {
				continue
			}
			region := v.Region
			if region == "" {
				region = v.RegionID
			}
			items = append(items, v)
			rows = append(rows, []string{v.ID, v.Name, v.State, fmt.Sprintf("%s × %d", gpuModel(v.GPU), v.Count), region, v.Charge})
		}
		return a.print(items, table([]string{"实例 ID", "名称", "状态", "GPU", "区域", "计费"}, rows))
	})
	paging(list, &page, &size)
	list.Flags().StringVar(&filter, "status", "", "仅显示指定状态，例如 running")
	status := command("status <实例>", "查询实例状态", nil, 1, 1, func(args []string) error {
		id, e := a.resolve(args[0])
		if e != nil {
			return e
		}
		state, e := a.status(a.ctx, id)
		if e != nil {
			return e
		}
		return a.print(Params{"uuid": id, "status": state}, id+"  "+state)
	})
	var target string
	var timeout time.Duration
	wait := command("wait <实例>", "等待实例开机或关机", nil, 1, 1, func(args []string) error {
		if target != "running" && target != "stopped" {
			return bad("--for 仅支持 running 或 stopped")
		}
		if timeout <= 0 {
			return bad("--wait-timeout 必须为正")
		}
		id, e := a.resolve(args[0])
		if e != nil {
			return e
		}
		state, e := a.await(id, target, timeout)
		if e != nil {
			return e
		}
		return a.print(Params{"uuid": id, "status": state}, id+"  "+state)
	})
	wait.Flags().StringVar(&target, "for", "running", "目标状态 running 或 stopped")
	wait.Flags().DurationVar(&timeout, "wait-timeout", 10*time.Minute, "最长等待时间")
	show := command("show <实例>", "查看资源和连接信息，自动隐藏凭据", []string{"detail", "snapshot", "info"}, 1, 1, func(v []string) error {
		s, e := a.snapshot(v[0])
		if e != nil {
			return e
		}
		return a.print(s, s.display())
	})
	return []*cobra.Command{list, status, show, wait, a.changeCommand("create"), a.changeCommand("power_on"), a.changeCommand("power_off"), a.changeCommand("release")}
}

type options struct {
	gpu, spec, img, cuda, name, start, confirm string
	count, disk                                int
	regions                                    []string
	yes, dry, wait                             bool
	timeout                                    time.Duration
}

var codeFormat = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)
var imageID = regexp.MustCompile(`^(base-)?image-[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

func (o options) payload(op string) (Params, error) {
	p := Params{}
	if o.wait && o.timeout <= 0 {
		return nil, bad("--wait-timeout 必须为正")
	}
	if o.name != "" && (strings.TrimSpace(o.name) == "" || singleLine(o.name) != o.name) {
		return nil, bad("名称不能仅包含空白或控制符")
	}
	switch op {
	case "create":
		if (o.spec == "") == (o.gpu == "") {
			return nil, bad("请用 --gpu 指定 GPU，或用 --gpu-id 指定规格 ID，二选一")
		}
		if o.spec == "" {
			spec, e := gpuID(o.gpu)
			if e != nil {
				return nil, e
			}
			o.spec = spec
		}
		if !codeFormat.MatchString(o.spec) {
			return nil, bad("规格 ID 格式无效")
		}
		if !imageID.MatchString(o.img) {
			return nil, bad("请用 --image 指定 image- 或 base-image- 开头的镜像 ID")
		}
		cuda, e := parseCUDA(o.cuda)
		if e != nil {
			return nil, e
		}
		if o.count < 1 || o.count > 4 {
			return nil, bad("--count 必须在 1 至 4 之间")
		}
		if o.disk < 0 || o.disk > 500 {
			return nil, bad("--disk 必须在 0 至 500 GB 之间")
		}
		p = Params{"gpu_spec_uuid": o.spec, "req_gpu_amount": o.count, "image_uuid": o.img, "cuda_v_from": cuda, "expand_system_disk_by_gb": o.disk}
		if len(o.regions) > 0 {
			for _, r := range o.regions {
				if !codeFormat.MatchString(r) {
					return nil, bad("无效的地区 ID")
				}
			}
			p["data_center_list"] = o.regions
		}
		if o.name != "" {
			p["instance_name"] = o.name
		}
	case "power_on":
		p["payload"] = "gpu"
	case "image/save":
		if strings.TrimSpace(o.name) == "" {
			return nil, bad("请通过 --name 指定镜像名称")
		}
		p["image_name"] = o.name
	}
	if o.start != "" {
		p["start_command"] = o.start
	}
	return p, nil
}
func (a *app) preview(op string, body Params) error {
	if _, ok := body["start_command"]; ok {
		body["start_command"] = "[已隐藏启动命令]"
	}
	plan := Params{"dry_run": true, "method": "POST", "url": apiHost + prefix + op, "body": body}
	b, _ := json.MarshalIndent(body, "", "  ")
	return a.print(plan, fmt.Sprintf("离线预览 · 未发送请求\nPOST %s%s%s\n%s", apiHost, prefix, op, b))
}

func (a *app) changeCommand(op string) *cobra.Command {
	var use, desc string
	var aliases []string
	argc := 1
	switch op {
	case "create":
		use = "new"
		desc = "按量创建 GPU 实例"
		aliases = []string{"create"}
		argc = 0
	case "power_on":
		use = "start <实例>"
		desc = "以 GPU 模式开机"
		aliases = []string{"on"}
	case "power_off":
		use = "stop <实例>"
		desc = "关机并保留实例"
		aliases = []string{"off"}
	case "release":
		use = "release <实例>"
		desc = "永久释放已关机实例，须核对完整 ID"
	case "image/save":
		use = "save-image <实例>"
		desc = "将实例保存为私有镜像"
	}
	var o options
	c := command(use, desc, aliases, argc, argc, func(args []string) error {
		p, e := o.payload(op)
		if e != nil {
			return e
		}
		id := ""
		if argc == 1 {
			if o.dry {
				if !validID.MatchString(args[0]) {
					return bad("离线预览不会查询名称，请提供完整 pro- 实例 ID")
				}
				id = args[0]
			} else {
				if !o.yes && op != "release" && (!isTerminal(a.in) || a.json) {
					return bad("未提交，脚本调用写操作须明确加 --yes")
				}
				if op == "release" && o.confirm == "" && (!isTerminal(a.in) || a.json) {
					return bad("释放必须使用 --confirm 完整实例ID")
				}
				id, e = a.resolve(args[0])
				if e != nil {
					return e
				}
			}
			p["instance_uuid"] = id
		}
		if o.dry {
			return a.preview(op, p)
		}
		if op == "release" && o.confirm != "" && o.confirm != id {
			return bad("确认 ID 不一致，已取消释放")
		}
		if op == "create" && !o.yes && (!isTerminal(a.in) || a.json) {
			return bad("按量创建可能计费。请先 --dry-run 预览，确认后加 --yes")
		}
		if e = a.authorize(); e != nil {
			return e
		}
		summary := desc + " " + id + "  ·  账号 " + a.label
		switch op {
		case "create":
			summary += fmt.Sprintf("  ·  %v × %d  ·  %s  ·  扩容 %d GB  ·  将产生费用", p["gpu_spec_uuid"], o.count, o.img, o.disk)
		case "power_on":
			summary += "  ·  开机后可能产生费用"
		case "power_off":
			summary += "  ·  会中断运行中的任务"
		case "image/save":
			summary += "  ·  " + o.name
		}
		if op == "release" {
			if o.confirm == "" {
				if e = a.confirm(false, summary+"，数据可能丢失。", id); e != nil {
					return e
				}
			}
			state, e := a.status(a.ctx, id)
			if e != nil {
				return e
			}
			if !stopped(state) {
				return fmt.Errorf("实例 %s 状态为 %s。未释放，请先执行 autodl stop %s --wait", id, state, id)
			}
		} else if e = a.confirm(o.yes, summary, ""); e != nil {
			return e
		}
		var image struct {
			ID string `json:"image_uuid"`
		}
		var result any
		if op == "create" {
			result = &id
		} else if op == "image/save" {
			result = &image
		}
		if e = a.request(a.ctx, "POST", prefix+op, p, result); e != nil {
			return e
		}
		if !validID.MatchString(id) {
			return errors.New("请求已发出，但实例 ID 无效。请先用 autodl list 核实，不要重复创建")
		}
		data := Params{"action": op, "uuid": id, "accepted": true}
		message := "请求已接受  ·  " + id + "  ·  " + op
		if op == "image/save" {
			if !imageID.MatchString(image.ID) {
				return errors.New("请求已发出，未收到镜像 ID，请用 autodl images 查看")
			}
			data["image_uuid"] = image.ID
			message = "镜像保存任务已提交  ·  " + image.ID + "  ·  用 autodl images 查看进度"
		}
		if o.wait {
			want := "running"
			if op == "power_off" {
				want = "stopped"
			}
			if !a.json {
				fmt.Fprintln(a.errout, message)
			}
			state, e := a.await(id, want, o.timeout)
			if e != nil {
				return fmt.Errorf("请求已提交 %s：%w", id, e)
			}
			message = id + "  " + state
			data["status"] = state
		}
		return a.print(data, message)
	})
	f := c.Flags()
	f.BoolVar(&o.dry, "dry-run", false, "仅在本地预览请求，不需要登录")
	if op == "release" {
		f.StringVar(&o.confirm, "confirm", "", "输入完整实例 ID 确认永久释放")
	} else {
		f.BoolVarP(&o.yes, "yes", "y", false, "确认执行，跳过交互确认")
	}
	if op == "create" || op == "power_on" || op == "power_off" {
		f.BoolVar(&o.wait, "wait", false, "等待目标状态再退出")
		f.DurationVar(&o.timeout, "wait-timeout", 10*time.Minute, "最长等待时间，例如 5m")
	}
	if op == "create" || op == "power_on" {
		f.StringVar(&o.start, "start-command", "", "开机后执行的命令，执行失败不会自动关机")
	}
	if op == "create" || op == "image/save" {
		f.StringVar(&o.name, "name", "", "实例备注或镜像名称")
	}
	if op == "create" {
		f.StringVar(&o.gpu, "gpu", "", "型号简写或已知规格，例如 5090、h800")
		f.StringVar(&o.spec, "gpu-id", "", "未收录的官方 GPU 规格 ID")
		f.IntVar(&o.count, "count", 1, "GPU 数量 1–4")
		f.IntVar(&o.disk, "disk", 0, "系统盘额外扩容 0–500 GB")
		f.StringVar(&o.img, "image", "", "公共或私有镜像 ID")
		f.StringVar(&o.cuda, "cuda", "", "主机驱动最低 CUDA 版本，例如 12.1 或 121")
		f.StringSliceVar(&o.regions, "region", nil, "地区 ID，逗号分隔，不指定则自动选择")
		c.Example = "  autodl new --gpu 5090 --count 1 --image image-xxx --cuda 12.1 --name 训练机 --dry-run"
	}
	return c
}
