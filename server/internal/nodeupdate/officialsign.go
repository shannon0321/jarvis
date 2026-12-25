package nodeupdate

import (
	"context"
	"os/exec"
	"runtime"

	"github.com/shannon0321/jarvis/server/internal/nodesign"
)

var officialRequirement = func(ctx context.Context, path string) ([]byte, error) {
	return exec.CommandContext(ctx, "/usr/bin/codesign", "-d", "-r-", path).CombinedOutput()
}

var officialVerify = func(ctx context.Context, path string) error {
	return exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", path).Run()
}

// OfficialSigned says whether path already carries a certificate-backed
// designated requirement, not merely an ad-hoc cdhash. It deliberately does
// not select a particular team: that is the release publisher's trust policy,
// not proof by itself that this package is authentic.
func OfficialSigned(ctx context.Context, path string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	out, err := officialRequirement(ctx, path)
	if err != nil || !nodesign.CertificateRequirement(string(out)) {
		return false
	}
	return officialVerify(ctx, path) == nil
}

// preserveOfficial keeps a certificate-backed signature already on a binary.
// A configured local certificate is not a license to replace another valid
// signature, and ad-hoc re-signing would break the release's permission grants.
func preserveOfficial(ctx context.Context, path string) bool {
	return OfficialSigned(ctx, path)
}
