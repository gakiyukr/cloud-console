// Package web 內嵌前端建置產物。web/dist 內含 Vite 建置的 SPA；
// 未建置時保留 placeholder index.html，確保 go build 不會因 embed 失敗。
package web

import "embed"

// Dist 是 SPA 靜態檔案。
//
//go:embed all:dist
var Dist embed.FS
