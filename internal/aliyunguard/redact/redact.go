// Package redact 移除錯誤訊息中的完整 URL：Telegram bot token 在路徑、
// 阿里雲 AccessKeyId 在 query，http 傳輸錯誤（*url.Error）會原樣印出整條 URL，
// 直接寫進主日誌與 state.json 會造成機密外洩。
package redact

import (
	"fmt"
	"net/url"
	"regexp"
)

var urlPattern = regexp.MustCompile(`https?://[^\s]+`)

// Error 把 *url.Error 換成不含 URL 的錯誤（保留操作與底層原因）；其餘原樣回傳。
func Error(err error) error {
	transport, ok := err.(*url.Error)
	if !ok {
		return err
	}
	if transport.Err != nil {
		return fmt.Errorf("%s 请求失败: %w", transport.Op, transport.Err)
	}
	return fmt.Errorf("%s: 请求失败", transport.Op)
}

// Text 移除字串中的完整 URL（含 query），供無法改變錯誤型別的寫入路徑使用。
func Text(message string) string {
	return urlPattern.ReplaceAllString(message, "[url已隐藏]")
}
