// Command printtags prints the -tags line of server/build-tags.txt (package buildtags):
//
//	cd server && go run ./internal/buildtags/printtags > build-tags.txt
package main

import (
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/buildtags"
)

func main() {
	fmt.Println(buildtags.Tags())
}
