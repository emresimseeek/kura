package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

func userCommand(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("use user create, user reset-password or user disable-2fa")
	}
	flags := flag.NewFlagSet("kura user "+args[0], flag.ContinueOnError)
	flags.SetOutput(out)
	var admin bool
	if args[0] == "create" {
		flags.BoolVar(&admin, "admin", false, "make the new account an administrator")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	var email, name string
	switch rest := flags.Args(); {
	case args[0] == "create" && len(rest) >= 2:
		email, name = rest[0], strings.Join(rest[1:], " ")
	case args[0] == "create":
		return errors.New("use kura user create [--admin] EMAIL NAME")
	case len(rest) != 1:
		return fmt.Errorf("use kura user %s EMAIL", args[0])
	default:
		email = rest[0]
	}

	s, err := open(ctx)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	switch args[0] {
	case "create":
		password, err := readPassword(in, out)
		if err != nil {
			return err
		}
		if _, err := s.AddUser(ctx, name, email, password, admin); err != nil {
			return err
		}
		fmt.Fprintln(out, "Created", email)
	case "reset-password":
		password, err := readPassword(in, out)
		if err != nil {
			return err
		}
		if err := s.SetPasswordByEmail(ctx, email, password); err != nil {
			return err
		}
		fmt.Fprintln(out, "The password was changed and all sessions were ended.")
	case "disable-2fa":
		if err := s.DisableTwoFactorByEmail(ctx, email); err != nil {
			return err
		}
		fmt.Fprintln(out, "Two-factor sign-in is off for", email)
	default:
		return fmt.Errorf("unknown command user %s", args[0])
	}
	return nil
}

// readPassword asks on a terminal without showing the input, and otherwise
// reads one line. Passwords are never arguments, which other users could see.
func readPassword(in io.Reader, out io.Writer) (string, error) {
	fmt.Fprint(out, "New password: ")
	defer fmt.Fprintln(out)
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		raw, err := term.ReadPassword(int(f.Fd()))
		return string(raw), err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if errors.Is(err, io.EOF) && line != "" {
		err = nil
	}
	return strings.TrimRight(line, "\r\n"), err
}
