// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"fmt"
	"github.com/spf13/cobra"
	"regexp"
	"strconv"
	"strings"
)

const balancePath = "/api/v1/dev/wallet/balance"

type gpu struct {
	Model string `json:"model"`
	ID    string `json:"gpu_spec_uuid"`
	Alias string `json:"alias"`
}

// Static catalog from https://www.autodl.com/docs/instance_pro_api/ (2026-12-16).
var gpus = []gpu{
	{"H800-80G", "h800", "H800"},
	{"4090-48G", "v-48g", "4090"},
	{"PRO6000-96G", "pro6000-p", "PRO6000"},
	{"4080(S)-32G", "v-32g-p", "4080S"},
	{"3090-48G", "v-48g-350w", "3090"},
	{"5090-32G", "5090-p", "5090"},
	{"4090D", "4090D", "4090D"},
}

type baseImage struct {
	ID        string `json:"image_uuid"`
	Framework string `json:"framework"`
	CUDA      string `json:"cuda"`
	Python    string `json:"python"`
}

var baseImages = []baseImage{
	{"base-image-12be412037", "PyTorch 1.9", "11.1", "3.8"},
	{"base-image-u9r24vthlk", "PyTorch 1.10", "11.3", "3.8"},
	{"base-image-l374uiucui", "PyTorch 1.11", "11.3", "3.8"},
	{"base-image-l2t43iu6uk", "PyTorch 2.0", "11.8", "3.8"},
	{"base-image-0gxqmciyth", "TensorFlow 2.5", "11.2", "3.8"},
	{"base-image-uxeklgirir", "TensorFlow 2.9", "11.2", "3.8"},
	{"base-image-4bpg0tt88l", "TensorFlow 1.15.5", "11.4", "3.x"},
	{"base-image-mbr2n4urrc", "Miniconda", "11.6", "3.8"},
	{"base-image-qkkhitpik5", "Miniconda", "10.2", "3.8"},
	{"base-image-h041hn36yt", "Miniconda", "11.1", "3.8"},
	{"base-image-7bn8iqhkb5", "Miniconda GL", "11.3", "3.8"},
	{"base-image-k0vep6kyq8", "Miniconda", "9.0", "3.6"},
	{"base-image-l2843iu23k", "TensorRT 8.5", "11.8", "3.8"},
}

func gpuID(value string) (string, error) {
	for _, v := range gpus {
		if strings.EqualFold(v.ID, value) || strings.EqualFold(v.Model, value) || strings.EqualFold(v.Alias, value) {
			return v.ID, nil
		}
	}
	return "", bad("未知 GPU 型号，请用 autodl gpus 查看，或通过 --gpu-id 指定新规格 ID")
}
func gpuModel(id string) string {
	for _, v := range gpus {
		if strings.EqualFold(v.ID, id) {
			return v.Model
		}
	}
	return id
}

var cudaFormat = regexp.MustCompile(`^[1-9][0-9]?\.?[0-9]$`)

func parseCUDA(s string) (int, error) {
	if !cudaFormat.MatchString(s) {
		return 0, bad("--cuda 需要 11.8 或 118 这样的版本号")
	}
	n, _ := strconv.Atoi(strings.ReplaceAll(s, ".", ""))
	return n, nil
}
func paging(c *cobra.Command, page, size *int) {
	c.Flags().IntVar(page, "page", 0, "页码，默认 0 自动读取所有页")
	c.Flags().IntVar(size, "page-size", 10, "每页条数 (1–100)")
}
func sizeText(n int64) string {
	if n <= 0 {
		return "—"
	}
	v := float64(n)
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if v < 1024 || unit == "TiB" {
			return fmt.Sprintf("%.1f %s", v, unit)
		}
		v /= 1024
	}
	return "—"
}
func (a *app) resourceCommands() []*cobra.Command {
	specs := command("gpus [关键词]", "离线查 GPU 规格与简写", []string{"specs"}, 0, 1, func(args []string) error {
		list := []gpu{}
		var rows [][]string
		for _, v := range gpus {
			if len(args) > 0 && !strings.Contains(strings.ToLower(v.Model+" "+v.ID+" "+v.Alias), strings.ToLower(args[0])) {
				continue
			}
			rows = append(rows, []string{v.Model, v.Alias, v.ID})
			list = append(list, v)
		}
		return a.print(list, table([]string{"型号", "--gpu", "规格 ID"}, rows))
	})
	var page, size int
	var public bool
	images := command("images", "查看私有镜像，--public 离线查公共镜像", nil, 0, 0, func(_ []string) error {
		var rows [][]string
		if public {
			for _, v := range baseImages {
				rows = append(rows, []string{v.ID, v.Framework, v.CUDA, v.Python})
			}
			return a.print(baseImages, table([]string{"公共镜像 ID", "环境", "CUDA", "Python"}, rows))
		}
		records, e := pages[image](a, "image/private/list", page, size)
		if e != nil {
			return e
		}
		for _, v := range records {
			rows = append(rows, []string{v.ID, v.Name, v.State, sizeText(v.Size), v.Created})
		}
		return a.print(records, table([]string{"镜像 ID", "名称", "状态", "大小", "创建时间"}, rows))
	})
	images.Flags().BoolVar(&public, "public", false, "使用官方附录的本地快照")
	paging(images, &page, &size)
	balance := command("balance", "查询余额、累计消费和代金券", []string{"usage"}, 0, 0, func([]string) error {
		var data struct {
			Assets  *int64 `json:"assets"`
			Spent   *int64 `json:"accumulate"`
			Voucher *int64 `json:"voucher_balance"`
		}
		if e := a.request(a.ctx, "POST", balancePath, nil, &data); e != nil {
			return e
		}
		if data.Assets == nil {
			return fmt.Errorf("余额响应缺少 assets 字段")
		}
		money := func(n *int64) string {
			if n == nil {
				return "—"
			}
			return fmt.Sprintf("¥%.3f", float64(*n)/1000)
		}
		return a.print(data, fmt.Sprintf("余额 %s    累计消费 %s    可用代金券 %s", money(data.Assets), money(data.Spent), money(data.Voucher)))
	})
	return []*cobra.Command{specs, images, a.changeCommand("image/save"), balance}
}
