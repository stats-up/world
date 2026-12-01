package main

import (
	"fmt"

	"world/internal/auth"
	"world/internal/config"
	"world/internal/store"
	"world/internal/web"
)

// mailAPITokenCommand crea (o reemplaza) el token de la API interna que usa el webmail para el
// "olvidé mi contraseña". Se guarda solo su hash: el token se muestra una vez.
func mailAPITokenCommand(cfg config.Config, args []string) error {
	st, err := store.Open(cfg.Path("world.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	if len(args) > 0 && args[0] == "--off" {
		if err := st.SetSetting(web.SettingMailAPIToken, ""); err != nil {
			return err
		}
		fmt.Println("API interna del webmail desactivada (el \"olvidé mi contraseña\" deja de funcionar).")
		return nil
	}
	if len(args) > 0 {
		return fmt.Errorf("opción desconocida: %s (uso: world mail-api-token [--off])", args[0])
	}
	replaced := st.Setting(web.SettingMailAPIToken) != ""
	token := auth.RandomToken(32)
	if err := st.SetSetting(web.SettingMailAPIToken, auth.HashToken(token)); err != nil {
		return err
	}
	fmt.Println("Token de la API interna del webmail:", token)
	fmt.Println("Ponlo en la variable WORLD_API_TOKEN del sitio del webmail (no se vuelve a mostrar).")
	fmt.Printf("El webmail llama a http://<gateway de su red Docker>:%s/internal/mail/recovery/...\n", cfg.Port())
	if replaced {
		fmt.Println("El token anterior dejó de funcionar.")
	}
	return nil
}
