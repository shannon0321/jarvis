package nodeupdate

import (
	"context"
	"errors"
	"testing"
)

func TestOfficialSignatureMustVerifyBeforePreservation(t *testing.T) {
	oldReq, oldVerify := officialRequirement, officialVerify
	t.Cleanup(func() { officialRequirement, officialVerify = oldReq, oldVerify })
	officialRequirement = func(context.Context, string) ([]byte, error) {
		return []byte(`designated => identifier "com.shannon0321.jarvis.personad" and anchor apple generic and certificate leaf[subject.OU] = "TEAM"`), nil
	}
	officialVerify = func(context.Context, string) error { return errors.New("broken signature") }
	if OfficialSigned(context.Background(), "/tmp/example") || preserveOfficial(context.Background(), "/tmp/example") {
		t.Fatal("accepted an invalid official signature")
	}
}

func TestAdHocIsNotAnOfficialSignature(t *testing.T) {
	oldReq := officialRequirement
	t.Cleanup(func() { officialRequirement = oldReq })
	officialRequirement = func(context.Context, string) ([]byte, error) {
		return []byte(`designated => cdhash H"1234"`), nil
	}
	if OfficialSigned(context.Background(), "/tmp/example") {
		t.Fatal("accepted ad-hoc cdhash as an official signature")
	}
}
