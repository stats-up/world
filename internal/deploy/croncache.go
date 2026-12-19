package deploy

import "world/internal/store"

// phpCacheSetup activa, solo para el cron, la caché de PHP en archivos. Cada comando de consola abre
// un PHP nuevo: con la caché en memoria vuelve a compilar todo el framework y la bota al terminar;
// en archivos se reutiliza, y cada arranque de Laravel gasta varias veces menos CPU.
//
//   - Se agrega con PHP_INI_SCAN_DIR, que heredan los procesos que abre schedule:run. El servidor web
//     (PHP-FPM) no cambia.
//   - validate_timestamps: si un archivo cambia dentro del contenedor (ej. config:cache), se recompila.
//   - Vive en el contenedor: cada deploy parte con la caché vacía.
//   - Si la carpeta no se puede escribir, el cron corre igual, sin la caché.
const phpCacheSetup = `world_oc=/tmp/world-opcache
if mkdir -p "$world_oc/files" "$world_oc/conf.d" 2>/dev/null && [ -w "$world_oc/files" ] && {
  [ -s "$world_oc/conf.d/world.ini" ] || {
    printf '%s\n' 'opcache.enable_cli=1' "opcache.file_cache=$world_oc/files" 'opcache.file_cache_only=1' \
      'opcache.validate_timestamps=1' 'opcache.revalidate_freq=0' > "$world_oc/world.ini.$$" &&
      mv "$world_oc/world.ini.$$" "$world_oc/conf.d/world.ini"
  } 2>/dev/null
}; then
  export PHP_INI_SCAN_DIR="${PHP_INI_SCAN_DIR-}:$world_oc/conf.d"
fi
unset world_oc
`

// cronScript es lo que se ejecuta con "sh -c" dentro del contenedor del sitio.
func cronScript(site *store.Site) string {
	if site.Kind != store.KindPHP {
		return site.CronCommand
	}
	return phpCacheSetup + site.CronCommand
}
