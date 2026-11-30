package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"strings"

	"world/internal/auth"
	"world/internal/config"
	"world/internal/store"
)

// Usuarios del panel. Todos son administradores completos (el panel controla Docker), por eso se
// crean solo desde el servidor: quien llega aquí ya tiene acceso root.

func addUserCommand(cfg config.Config, email string) error {
	email = strings.TrimSpace(email)
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return fmt.Errorf("email inválido: %q", email)
	}
	st, err := store.Open(cfg.Path("world.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	if n, _ := st.CountUsers(); n == 0 {
		return errors.New("todavía no hay administrador: créalo desde el panel con el código de instalación")
	}
	if _, err := st.UserByEmail(email); err == nil {
		return fmt.Errorf("ya existe un usuario %s (para darle una contraseña nueva: sudo world reset-password %s)", email, email)
	}
	pw := auth.RandomToken(12)
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if _, err := st.CreateUser(email, hash); err != nil {
		return err
	}
	fmt.Printf("Usuario %s creado. Contraseña temporal: %s\n", email, pw)
	fmt.Println("Entrégasela por un canal seguro; debe cambiarla en Perfil al ingresar y activar 2FA")
	fmt.Println("(si en Seguridad está \"Exigir 2FA a todos\", el panel se lo pedirá antes de dejarle usarlo).")
	fmt.Println("Ojo: todos los usuarios son administradores completos del panel.")
	return nil
}

func listUsersCommand(cfg config.Config) error {
	st, err := store.Open(cfg.Path("world.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	users, err := st.Users()
	if err != nil {
		return err
	}
	if len(users) == 0 {
		fmt.Println("Sin usuarios todavía (créalo desde el panel con el código de instalación).")
		return nil
	}
	fmt.Printf("%-36s %-5s %-17s %s\n", "EMAIL", "2FA", "CREADO", "ÚLTIMO INGRESO")
	for _, u := range users {
		twofa, last := "no", "nunca"
		if u.TOTPEnabled {
			twofa = "sí"
		}
		if !u.LastLogin.IsZero() {
			last = u.LastLogin.Format("2006-01-02 15:04")
		}
		fmt.Printf("%-36s %-5s %-17s %s\n", u.Email, twofa, u.CreatedAt.Format("2006-01-02 15:04"), last)
	}
	return nil
}

// deleteUserCommand pide escribir el email para confirmar (o --yes en scripts).
func deleteUserCommand(cfg config.Config, args []string, in io.Reader) error {
	var email string
	yes := false
	for _, a := range args {
		if a == "--yes" || a == "-y" {
			yes = true
		} else if email == "" {
			email = strings.TrimSpace(a)
		}
	}
	if email == "" {
		return errors.New("uso: world delete-user <email> [--yes]")
	}
	st, err := store.Open(cfg.Path("world.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	user, err := st.UserByEmail(email)
	if err != nil {
		return fmt.Errorf("no existe el usuario %s", email)
	}
	if n, _ := st.CountUsers(); n <= 1 {
		return errors.New("es el único usuario: no se puede eliminar (quedarías sin acceso al panel)")
	}
	if !yes {
		fmt.Printf("Se eliminará el usuario %s y se cerrarán sus sesiones abiertas. No se puede deshacer.\n", user.Email)
		fmt.Print("Escribe el email para confirmar: ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		if !strings.EqualFold(strings.TrimSpace(line), user.Email) {
			return errors.New("cancelado: el email no coincide")
		}
	}
	if err := st.DeleteUser(user.ID); err != nil {
		return err
	}
	fmt.Printf("Usuario %s eliminado y sus sesiones cerradas.\n", user.Email)
	return nil
}
