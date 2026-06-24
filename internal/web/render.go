// Package web 提供 HTTP 服务、模板渲染与请求处理。
package web

import (
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Renderer 封装 html/template，预编译全部模板。
type Renderer struct {
	mu   sync.RWMutex
	tmpl *template.Template
}

// NewRenderer 从 templateDir 递归加载所有 .html 模板。
func NewRenderer(templateDir string) (*Renderer, error) {
	funcMap := template.FuncMap{
		"joinIPs": func(ips []string) string {
			return strings.Join(ips, ",")
		},
	}

	tmpl := template.New("").Funcs(funcMap)

	// 规范化基准目录（处理 Windows 路径分隔符）
	absBase, err := filepath.Abs(templateDir)
	if err != nil {
		return nil, fmt.Errorf("解析模板目录失败: %w", err)
	}

	err = filepath.Walk(absBase, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(path) != ".html" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("读取模板 %s 失败: %w", path, err)
		}
		// 用 filepath.Rel 获取相对路径，再转为正斜杠
		rel, err := filepath.Rel(absBase, path)
		if err != nil {
			return fmt.Errorf("计算相对路径失败: %w", err)
		}
		name := filepath.ToSlash(rel)
		if _, err := tmpl.New(name).Parse(string(data)); err != nil {
			return fmt.Errorf("解析模板 %s 失败: %w", name, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &Renderer{tmpl: tmpl}, nil
}

// RenderPage 渲染完整页面到 writer。
func (r *Renderer) RenderPage(w io.Writer, name string, data any) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tmpl.ExecuteTemplate(w, name, data)
}

// RenderPartial 渲染 HTML 片段为字符串（供 SSE 推送）。
func (r *Renderer) RenderPartial(name string, data any) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var buf strings.Builder
	if err := r.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("渲染片段 %s 失败: %w", name, err)
	}
	return buf.String(), nil
}
