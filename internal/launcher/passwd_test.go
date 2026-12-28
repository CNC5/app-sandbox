package launcher

import "testing"

const (
	basePW = "root:x:0:0:root:/root:/bin/bash\nnobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n"
	baseGR = "root:x:0:\nusers:x:100:\nnogroup:x:65534:\n"
)

func TestUserFiles(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pw, gr   string
		uid, gid int
		wantPW   string
		wantGR   string
	}{
		{"appends", basePW, baseGR, 1000, 1000,
			basePW + "sandbox:x:1000:1000:sandbox:/home/sandbox:/bin/bash\n",
			baseGR + "sandbox:x:1000:\n"},
		{"existing gid is the primary group", basePW, baseGR, 1000, 100,
			basePW + "sandbox:x:1000:100:sandbox:/home/sandbox:/bin/bash\n",
			baseGR},
		{"replaces the same uid and name", basePW + "old:x:1000:1000::/home/old:/bin/sh\nsandbox:x:1001:1001::/x:/bin/sh\n",
			baseGR + "sandbox:x:1001:\n", 1000, 1000,
			basePW + "sandbox:x:1000:1000:sandbox:/home/sandbox:/bin/bash\n",
			baseGR + "sandbox:x:1000:\n"},
		{"root is left alone", basePW, baseGR, 0, 0, basePW, baseGR},
	} {
		pw, gr := userFiles([]byte(tc.pw), []byte(tc.gr), tc.uid, tc.gid)
		if string(pw) != tc.wantPW {
			t.Errorf("%s: passwd =\n%s\nwant\n%s", tc.name, pw, tc.wantPW)
		}
		if string(gr) != tc.wantGR {
			t.Errorf("%s: group =\n%s\nwant\n%s", tc.name, gr, tc.wantGR)
		}
	}
}
