// Command icloud-test tries uploads to an iCloud Music Library without the app.
//
//	go run ./cmd/icloud-test login          sign in; asks for the Apple ID, password and code
//	go run ./cmd/icloud-test upload FILE    upload a song and print its cloud ID
//	go run ./cmd/icloud-test find TITLE     list uploaded songs with this exact title
//	go run ./cmd/icloud-test delete ID      delete one song from the library, everywhere
//	go run ./cmd/icloud-test logout         forget the sign-in on this computer
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"
	"golang.org/x/term"

	"leaks-manager/internal/icloud"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	// The folder holds the sign-in, so it is kept out of the repository.
	state := flag.String("state", filepath.Join(config, "leaks-manager-icloud-test"), "folder for the sign-in")
	flag.Parse()

	manager, err := amcore.Open(*state, amcore.ManagerOptions{DisableDiskKeyCache: true})
	if err != nil {
		return err
	}
	defer manager.Close()

	command, arg := flag.Arg(0), flag.Arg(1)
	switch command {
	case "login":
		return login(ctx, manager)
	case "logout":
		for _, account := range manager.Accounts() {
			if err := manager.RemoveAccount(account.ID); err != nil {
				return err
			}
		}
		return nil
	case "upload", "find", "delete":
		if arg == "" {
			return fmt.Errorf("%s needs an argument", command)
		}
	default:
		return errors.New("use login, upload FILE, find TITLE, delete ID or logout")
	}

	account, _, err := manager.Account("")
	if err != nil {
		return fmt.Errorf("sign in first: %w", err)
	}
	library, err := account.CloudLibrary(
		cloudlibrary.WithLibraryName("Leaks Manager"), cloudlibrary.WithMachineName("Leaks Manager"))
	if err != nil {
		return err
	}
	switch command {
	case "upload":
		return upload(ctx, library, arg)
	case "find":
		return find(ctx, library, arg)
	default:
		return remove(ctx, library, arg)
	}
}

func login(ctx context.Context, manager *amcore.Manager) error {
	in := bufio.NewReader(os.Stdin)
	username, err := ask(in, "Apple ID: ", false)
	if err != nil {
		return err
	}
	password, err := ask(in, "Password: ", true)
	if err != nil {
		return err
	}
	result, err := manager.StartLogin(ctx, username, password)
	for err == nil && result.Status == amcore.LoginStatusNeedsTwoStep {
		var code string
		if code, err = ask(in, "Two-factor code: ", false); err != nil {
			return err
		}
		next, submitErr := manager.SubmitTwoFactor(ctx, result.LoginID, code)
		if errors.Is(submitErr, amcore.ErrInvalidTwoStepCode) {
			fmt.Fprintln(os.Stderr, "That code was not accepted.")
			continue
		}
		result, err = next, submitErr
	}
	if err != nil {
		return err
	}
	fmt.Println("Signed in.")
	return nil
}

func ask(in *bufio.Reader, prompt string, secret bool) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if fd := int(os.Stdin.Fd()); secret && term.IsTerminal(fd) {
		line, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(line), err
	}
	line, err := in.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func upload(ctx context.Context, library *cloudlibrary.Client, path string) error {
	req, err := icloud.NewUpload(path)
	if err != nil {
		return err
	}
	start := time.Now()
	result, err := library.Upload(ctx, req)
	if err != nil {
		return err
	}
	fmt.Printf("Uploaded %q in %s: cloud ID %d, library ID %s, match status %d, available %d, %d bytes of audio, %d of artwork\n",
		req.Metadata.Title, time.Since(start).Round(time.Millisecond), result.CloudID, result.UniversalID,
		result.MatchStatus, result.Available, result.UploadedBytes, result.ArtworkBytes)
	return nil
}

func find(ctx context.Context, library *cloudlibrary.Client, title string) error {
	tracks, _, err := library.ListTracks(ctx)
	if err != nil {
		return err
	}
	found := 0
	for _, track := range tracks {
		if track.Title == title {
			found++
			fmt.Printf("%d\t%s\t%s\t%s\t%s, %d ms, available %d\n", track.CloudID, track.Title, track.Artist,
				track.Album, track.Format, track.DurationMS, track.Available)
		}
	}
	fmt.Printf("%d of %d songs in the library match\n", found, len(tracks))
	return nil
}

func remove(ctx context.Context, library *cloudlibrary.Client, arg string) error {
	id, err := strconv.ParseUint(arg, 10, 32)
	if err != nil || id == 0 {
		return fmt.Errorf("%q is not a cloud ID", arg)
	}
	if _, err := library.DeleteTracks(ctx, []uint32{uint32(id)}, cloudlibrary.DeleteEverywhere); err != nil {
		return err
	}
	fmt.Println("Deleted", id)
	return nil
}
