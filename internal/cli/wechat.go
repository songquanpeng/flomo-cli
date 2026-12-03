package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"

	"github.com/skip2/go-qrcode"
	"github.com/songquanpeng/flomo-cli/internal/flomo"
	"golang.org/x/term"
)

func (rt *runtime) loginWithWeChat(ctx context.Context, client *flomo.Client, noOpen bool) (flomo.Session, error) {
	challenge, err := client.StartWeChatLogin(ctx)
	if err != nil {
		return flomo.Session{}, err
	}
	code, err := qrcode.New(challenge.URL, qrcode.Medium)
	if err != nil {
		return flomo.Session{}, fmt.Errorf("encode WeChat QR code: %w", err)
	}
	fmt.Fprintln(rt.errOut, "请用微信扫描二维码并确认登录 flomo。")
	if !noOpen {
		if terminal, ok := rt.errOut.(*os.File); ok && printTerminalQR(terminal, code.Bitmap()) {
			return client.WaitWeChatLogin(ctx, challenge)
		}
	}
	png, err := code.PNG(360)
	if err != nil {
		return flomo.Session{}, fmt.Errorf("encode WeChat QR image: %w", err)
	}
	file, err := os.CreateTemp("", "flomo-wechat-*.png")
	if err != nil {
		return flomo.Session{}, fmt.Errorf("create WeChat QR image: %w", err)
	}
	path := file.Name()
	defer os.Remove(path)
	_, writeErr := file.Write(png)
	closeErr := file.Close()
	if writeErr != nil {
		return flomo.Session{}, fmt.Errorf("write WeChat QR image: %w", writeErr)
	}
	if closeErr != nil {
		return flomo.Session{}, fmt.Errorf("close WeChat QR image: %w", closeErr)
	}
	fmt.Fprintf(rt.errOut, "二维码图片: %s\n", path)
	if !noOpen {
		openQRImage(path)
	}
	return client.WaitWeChatLogin(ctx, challenge)
}

func printTerminalQR(terminal *os.File, bitmap [][]bool) bool {
	fd := int(terminal.Fd())
	if !term.IsTerminal(fd) || os.Getenv("TERM") == "dumb" {
		return false
	}
	size := len(bitmap)
	cols, rows, err := term.GetSize(fd)
	if err == nil && (cols > 0 && size >= cols || rows > 0 && (size+1)/2 >= rows) {
		return false
	}
	var output strings.Builder
	// Two vertical modules per character make the QR square in a monospace terminal.
	for y := 0; y < size; y += 2 {
		output.WriteString("\x1b[30;107m")
		for x := 0; x < size; x++ {
			upper := bitmap[y][x]
			lower := y+1 < size && bitmap[y+1][x]
			switch {
			case upper && lower:
				output.WriteRune('█')
			case upper:
				output.WriteRune('▀')
			case lower:
				output.WriteRune('▄')
			default:
				output.WriteByte(' ')
			}
		}
		output.WriteString("\x1b[0m\n")
	}
	_, err = terminal.WriteString(output.String())
	return err == nil
}

func openQRImage(path string) {
	var viewer *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		viewer = exec.Command("open", path)
	case "linux":
		viewer = exec.Command("xdg-open", path)
	case "windows":
		viewer = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path)
	default:
		return
	}
	if viewer.Start() == nil {
		go func() { _ = viewer.Wait() }()
	}
}
