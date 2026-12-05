package account

import (
	"reflect"
	"testing"
)

// TestParseCookieInputStripsQuotes 验证导入时自动去掉值两端的双引号。
func TestParseCookieInputStripsQuotes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  map[string]string
	}{
		{
			name:  "Header String 带引号",
			input: `X-APPLE-WEBAUTH-USER="v=1:s=1:d=123"; X-APPLE-WEBAUTH-TOKEN=token`,
			want:  map[string]string{"X-APPLE-WEBAUTH-USER": "v=1:s=1:d=123", "X-APPLE-WEBAUTH-TOKEN": "token"},
		},
		{
			name:  "Header String 引号外有空白",
			input: `X-APPLE-WEBAUTH-USER= "v=1:s=1:d=123" `,
			want:  map[string]string{"X-APPLE-WEBAUTH-USER": "v=1:s=1:d=123"},
		},
		{
			name:  "JSON 值带转义引号",
			input: `{"X-APPLE-WEBAUTH-USER":"\"v=1:s=1:d=123\"","X-APPLE-WEBAUTH-TOKEN":"token"}`,
			want:  map[string]string{"X-APPLE-WEBAUTH-USER": "v=1:s=1:d=123", "X-APPLE-WEBAUTH-TOKEN": "token"},
		},
		{
			name:  "JSON 只有引号的值被丢弃",
			input: `{"X-APPLE-WEBAUTH-USER":"\"v=1:s=1:d=123\"","empty":"\"\""}`,
			want:  map[string]string{"X-APPLE-WEBAUTH-USER": "v=1:s=1:d=123"},
		},
		{
			name:  "无引号的值保持不变",
			input: `X-APPLE-WEBAUTH-USER=v=1:s=1:d=123`,
			want:  map[string]string{"X-APPLE-WEBAUTH-USER": "v=1:s=1:d=123"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseCookieInput(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseCookieInput() = %#v, want %#v", got, tc.want)
			}
		})
	}
}
