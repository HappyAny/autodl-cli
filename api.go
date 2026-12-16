// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	apiHost = "https://api.autodl.com"
	prefix  = "/api/v1/dev/instance/pro/"
	limit   = 8 << 20
)

type Params map[string]any
type envelope struct {
	Code      string          `json:"code"`
	RequestID string          `json:"request_id"`
	Data      json.RawMessage `json:"data"`
}

var safeCode = regexp.MustCompile("^[a-zA-Z0-9_-]{1,80}$")

func (a *app) request(ctx context.Context, method, path string, body Params, dst any) error {
	if err := a.authorize(); err != nil {
		return err
	}
	queryMode := false
	for {
		var payload io.Reader
		dest := apiHost + path
		if queryMode {
			dest += "?" + url.Values{"instance_uuid": {body["instance_uuid"].(string)}}.Encode()
		} else if body != nil {
			b, e := json.Marshal(body)
			if e != nil {
				return e
			}
			payload = bytes.NewReader(b)
		}
		req, e := http.NewRequestWithContext(ctx, method, dest, payload)
		if e != nil {
			return e
		}
		req.Header.Set("Authorization", a.auth)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "autodl-cli/"+version)
		resp, e := a.client.Do(req)
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if method == "POST" && path != prefix+"list" && path != prefix+"image/private/list" && path != balancePath {
				return fmt.Errorf("请求中断，操作可能已提交。请先查询实例或镜像，避免重复操作。%w", e)
			}
			return fmt.Errorf("连接 AutoDL 失败：%w", e)
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if e != nil || len(data) > limit {
			return errors.New("无法完整读取 AutoDL 响应，请查询当前状态")
		}
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return errors.New("鉴权或权限检查失败，请检查开发者 Token 和实名认证")
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return errors.New("拒绝 API 重定向，未转发凭据")
		}
		var result envelope
		parsed := json.Unmarshal(data, &result) == nil
		if parsed && method == "GET" && !queryMode && result.Code == "RequestParameterIsWrong" && body["instance_uuid"] != nil {
			queryMode = true
			continue
		}
		if !parsed || resp.StatusCode < 200 || resp.StatusCode >= 300 || result.Code != "Success" {
			reason := fmt.Sprintf("AutoDL 请求失败 (HTTP %d)", resp.StatusCode)
			if safeCode.MatchString(result.Code) {
				reason += " " + result.Code
			}
			if safeCode.MatchString(result.RequestID) {
				reason += " · request_id=" + result.RequestID
			}
			if !parsed {
				reason += "，响应不是有效 JSON"
			}
			return errors.New(reason)
		}
		if dst != nil {
			if len(result.Data) == 0 || string(result.Data) == "null" || json.Unmarshal(result.Data, dst) != nil {
				return errors.New("AutoDL 未返回预期数据，请核对实例或镜像状态")
			}
		}
		return nil
	}
}

var validID = regexp.MustCompile("^pro-[A-Za-z0-9][A-Za-z0-9_-]{0,95}$")

type instance struct {
	ID       string `json:"uuid"`
	Name     string `json:"name"`
	State    string `json:"status"`
	SubState string `json:"sub_status,omitempty"`
	Region   string `json:"region_name,omitempty"`
	RegionID string `json:"region_sign,omitempty"`
	GPU      string `json:"gpu_spec_uuid,omitempty"`
	Count    int    `json:"req_gpu_amount"`
	Charge   string `json:"charge_type,omitempty"`
	Created  string `json:"created_at,omitempty"`
}
type image struct {
	ID      string `json:"image_uuid"`
	Name    string `json:"name"`
	State   string `json:"status"`
	Size    int64  `json:"image_size"`
	Created string `json:"create_at"`
}

func pages[T any](a *app, path string, page, size int) ([]T, error) {
	if page < 0 || size < 1 || size > 100 {
		return nil, bad("页码必须非负，每页条数为 1 至 100")
	}
	all := make([]T, 0)
	for i := max(page, 1); ; i++ {
		var result struct {
			List  []T `json:"list"`
			Max   int `json:"max_page"`
			Page  int `json:"page_index"`
			Total int `json:"result_total"`
			Size  int `json:"page_size"`
		}
		if err := a.request(a.ctx, "POST", prefix+path, Params{"page_index": i, "page_size": size}, &result); err != nil {
			return nil, err
		}
		if result.Page != 0 && result.Page != i {
			return nil, errors.New("服务端返回异常页码，已停止查询")
		}
		all = append(all, result.List...)
		if result.Max == 0 && result.Total > 0 {
			n := result.Size
			if n <= 0 {
				n = size
			}
			result.Max = (result.Total + n - 1) / n
		}
		if page > 0 || i >= result.Max {
			break
		}
		if i >= 1000 || len(result.List) == 0 {
			return nil, errors.New("分页不完整，请指定实例 ID 或 --page 查询")
		}
	}
	return all, nil
}

func (a *app) resolve(name string) (string, error) {
	if validID.MatchString(name) {
		return name, nil
	}
	if strings.TrimSpace(name) == "" || singleLine(name) != name {
		return "", bad("请提供实例 ID 或完整备注名")
	}
	rows, err := pages[instance](a, "list", 0, 10)
	if err != nil {
		return "", err
	}
	found := ""
	for _, row := range rows {
		if row.Name == name {
			if found != "" {
				return "", fmt.Errorf("多个实例名为 %q，请改用完整 ID", name)
			}
			if !validID.MatchString(row.ID) {
				return "", errors.New("实例 ID 无效")
			}
			found = row.ID
		}
	}
	if found == "" {
		return "", fmt.Errorf("找不到 %q，请运行 autodl list", name)
	}
	return found, nil
}

func (a *app) status(ctx context.Context, id string) (string, error) {
	var state string
	if err := a.request(ctx, "GET", prefix+"status", Params{"instance_uuid": id}, &state); err != nil {
		return "", err
	}
	if state == "" || singleLine(state) != state {
		return "", errors.New("未返回有效实例状态")
	}
	return strings.ToLower(state), nil
}
