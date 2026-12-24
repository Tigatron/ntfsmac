//go:build !darwin || !arm64

package desktop

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

func systemReader(*xpc.Client) volume.Reader { return nil }

func Run(args []string) int {
	if slices.Contains(args, "--inspect") && slices.Contains(args, "--demo") {
		fmt.Println(newDesktop(true).InspectReport(context.Background()))
		return 0
	}
	fmt.Fprintln(os.Stderr, "NTFSGo 桌面端需要 Apple Silicon Mac。")
	return 1
}
