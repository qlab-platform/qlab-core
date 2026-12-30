package notifications

import (
	"errors"
	"fmt"

	"golang.org/x/term"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
)

func Configure(args []string) error {
	if len(args) != 1 || !term.IsTerminal(0) {
		return errors.New("run sudo qlab gateway telegram in an interactive terminal")
	}
	fmt.Print("Telegram bot token (hidden) > ")
	token, err := term.ReadPassword(0)
	fmt.Println()
	if err != nil || !BotToken.Match(token) {
		return errors.New("invalid token format")
	}
	fmt.Print("Telegram chat ID (hidden) > ")
	id, err := term.ReadPassword(0)
	fmt.Println()
	if err != nil || !ChatID.Match(id) {
		return errors.New("expected numeric chat ID")
	}
	if err = kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta(Name), "data": map[string][]byte{"token": token, "chat-id": id}}); err != nil {
		return errors.New("cannot update notifier secret")
	}
	fmt.Println("Saved. The notifier reloads credentials automatically.")
	return nil
}
