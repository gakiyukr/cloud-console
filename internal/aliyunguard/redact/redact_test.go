package redact

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestErrorStripsURL(t *testing.T) {
	token := "bot123456:AAEsecret"
	inner := errors.New("dial tcp: i/o timeout")
	transport := &url.Error{Op: "Post", URL: "https://api.telegram.org/" + token + "/sendMessage", Err: inner}
	out := Error(transport)
	if strings.Contains(out.Error(), token) || strings.Contains(out.Error(), "api.telegram.org") {
		t.Fatalf("URL 未被脫敏: %v", out)
	}
	if !strings.Contains(out.Error(), "dial tcp") {
		t.Fatalf("底層原因應保留: %v", out)
	}
	if Error(inner) != inner {
		t.Fatal("非 *url.Error 應原樣回傳")
	}
}

func TestTextStripsURL(t *testing.T) {
	message := "请求 https://ecs.aliyuncs.com/?AccessKeyId=LTAIsecret&Signature=x 失败"
	out := Text(message)
	if strings.Contains(out, "LTAIsecret") || strings.Contains(out, "aliyuncs.com") {
		t.Fatalf("URL 未被脫敏: %s", out)
	}
	if !strings.Contains(out, "失败") {
		t.Fatalf("其餘文字應保留: %s", out)
	}
}
