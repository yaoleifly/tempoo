package i18n

import "testing"

func TestRebrandAlma(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Alma", "Tempoo"},
		{"显示 Alma", "显示 Tempoo"},
		{"退出 Alma", "退出 Tempoo"},
		{"Alma 服务没有响应", "Tempoo 服务没有响应"},
		{"Alma 和 Herdr", "Tempoo 和 Herdr"},
		{"Alma's own chats", "Tempoo's own chats"},
		{"退出 Alma 后继续运行 alma-server", "退出 Tempoo 后继续运行 alma-server"},
		{"Visit alma.now or run alma CLI", "Visit alma.now or run alma CLI"},
		{"Almanac stays Almanac", "Almanac stays Almanac"},
		{"Alma-extra stays Alma-extra", "Alma-extra stays Alma-extra"},
	}
	for _, c := range cases {
		if got := rebrandAlma(c.in); got != c.want {
			t.Errorf("rebrandAlma(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
