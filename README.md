# world

Panel web liviano para publicar sitios en contenedores Docker en tu propio servidor:
dominios, subdominios y certificados SSL automáticos, deploy desde GitHub y variables
de ambiente cifradas, todo desde una interfaz web.

- **Liviano:** un solo binario en Go con SQLite. Consume pocas decenas de MB de RAM.
- **Sitios PHP/Laravel, estáticos o con Dockerfile propio.**
- **Repositorios privados de GitHub** mediante deploy keys generadas por el panel.
- **SSL automático** con Traefik y Let's Encrypt.
- **Se actualiza solo:** revisa este repositorio cada minuto y, si hay cambios, se recompila y se reinicia. Si algo falla, vuelve a la versión anterior.
- **Deploy automático de los sitios:** revisa la rama de cada sitio cada minuto y despliega solo cuando hay commits nuevos.

```
Internet ──► Traefik (:80/:443, SSL automático)
               ├── panel.tudominio.cl → panel world (servicio systemd en el host)
               ├── tusitio.cl         → contenedor del sitio (nginx + PHP-FPM)
               └── api.tusitio.cl     → contenedor de otro sitio
```

---

## Requisitos

- Un servidor con **Ubuntu 24.04 LTS**, por ejemplo una instancia de AWS Lightsail.
  - Se recomiendan **2 GB de RAM o más**. Con 1 GB funciona para pocos sitios pequeños.
- **Firewall de Lightsail** (consola de AWS → tu instancia → *Networking* → *IPv4 Firewall*). Abre estos puertos:
  - `TCP 22` (SSH, viene abierto por defecto)
  - `TCP 80` y `TCP 443` (sitios y certificados SSL)
  - `TCP 9000` (panel, **solo hasta** configurarle un dominio; después ciérralo). Si instalas con otro puerto (`--port`), abre ese.
- **IP estática** de Lightsail asignada a la instancia, para que tus dominios no dejen de apuntar al servidor.
- **Un dominio**, cuando quieras publicar sitios. Para probar sin dominio puedes usar `sslip.io` (ver más abajo).

## Instalación

Conéctate por SSH al servidor y ejecuta:

```bash
sudo apt update && sudo apt install -y git
```

```bash
sudo git clone https://github.com/stats-up/world.git /opt/world
```

```bash
sudo bash /opt/world/scripts/install.sh
```

El instalador:

1. Instala Docker (repositorio oficial) y configura la rotación de logs.
2. Crea memoria swap si el servidor tiene menos de 2 GB de RAM.
3. Compila el panel dentro de un contenedor (el servidor no necesita tener Go instalado).
4. Lo deja corriendo como servicio (`world`) y activa el auto-update (`world-update.timer`). Si prefieres aplicar las actualizaciones a mano, instala con `--auto-update off` (ver [Actualizaciones](#actualizaciones-del-panel)).
5. Detecta la IP desde la que te conectaste por SSH y la deja como **única IP autorizada** para entrar por `IP:9000` (ver [Seguridad](#seguridad)).
6. Al final te muestra la **URL del panel**, el **código de instalación**, la IP autorizada y el comando del túnel SSH.

Puedes ejecutarlo de nuevo sin problemas: solo completa lo que falte.

### Usar otro puerto

El panel escucha en el puerto `9000` por defecto. Para usar otro, indícalo al instalar:

```bash
sudo bash /opt/world/scripts/install.sh --port 8443
```

En una instalación existente, el mismo comando cambia el puerto y reinicia el panel (Traefik y el auto-update lo toman solos).
El puerto queda en `WORLD_LISTEN` de `/etc/world/world.env`; también puedes editarlo a mano y luego ejecutar `sudo systemctl restart world`.
No se aceptan los puertos de Traefik y del correo (80, 443, 25, 465, 587, 993), y el instalador avisa si el puerto ya lo usa otro programa.
Recuerda abrir el puerto nuevo en el firewall (y cerrar el anterior). En el resto de esta guía, cambia `9000` por tu puerto.

## Primer ingreso

1. Abre `http://IP-DEL-SERVIDOR:9000`. Mientras el panel no tenga dominio, por `IP:9000` solo se entra desde la IP con la que hiciste la instalación (el instalador la detecta de tu sesión SSH y la muestra al final).
   Si tu IP cambia, autoriza la nueva con `sudo world allow-ip <ip>`, o entra sin abrir puertos con un túnel SSH:
   `ssh -L 9000:127.0.0.1:9000 ubuntu@IP-DEL-SERVIDOR` y abre `http://localhost:9000`.
2. Ingresa el **código de instalación**, tu email y una contraseña. Así nadie más puede crear el administrador si llega al panel antes que tú.
   Si no anotaste el código, puedes verlo en el servidor con:
   ```bash
   sudo cat /var/lib/world/setup-token
   ```
3. En **Perfil**, activa la verificación en dos pasos (2FA). Es muy recomendable, porque quien entra al panel controla el servidor.

## Usuarios del panel

El primer administrador se crea en el primer ingreso. Los demás se crean desde el servidor, por SSH:

```bash
sudo world add-user persona@tuempresa.cl
```

- Muestra una **contraseña temporal**. Entrégasela por un canal seguro; la persona debe cambiarla en **Perfil** al ingresar y activar 2FA. Si en **Seguridad** está activado *Exigir 2FA a todos*, el panel se lo pide antes de dejarle usarlo.
- `sudo world list-users` lista los usuarios, si tienen 2FA y su último ingreso.
- `sudo world delete-user persona@tuempresa.cl` elimina un usuario y cierra sus sesiones. Pide escribir el email para confirmar (`--yes` lo omite, para scripts). No se puede eliminar el último usuario.
- Si alguien olvidó su contraseña o perdió el teléfono: `sudo world reset-password <email>` o `sudo world disable-2fa <email>`.

**Todos los usuarios son administradores completos.** El panel controla Docker, lo que equivale a acceso root al servidor, así que solo crea usuarios para personas de total confianza. Por eso los usuarios se crean solo desde el servidor y no desde el panel: quien roba una sesión del panel no puede crearse una cuenta propia.

## Dominio del panel (HTTPS)

1. En tu proveedor de DNS, crea un registro **A**, por ejemplo `panel.tudominio.cl`, apuntando a la IP del servidor.
2. En el panel, ve a **Ajustes**, ingresa ese dominio y guarda.
3. En uno o dos minutos el panel queda disponible en `https://panel.tudominio.cl` con certificado válido.
4. Cierra el puerto `9000` en el firewall de Lightsail. Aunque quede abierto, cuando el dominio ya funciona con HTTPS world redirige todo acceso por `IP:9000` al dominio.

**¿Aún no tienes dominio?** Puedes usar `sslip.io`, un servicio público que resuelve cualquier nombre con la IP incluida a esa misma IP.
Por ejemplo, `panel.203-0-113-10.sslip.io` apunta a `203.0.113.10`, sin configurar nada. Sirve para probar, incluido el certificado SSL.
El panel te sugiere el nombre correcto en **Ajustes**.

## Publicar un sitio

1. **Sitios → + Nuevo sitio**.
2. **Repositorio:**
   - Privado: `git@github.com:usuario/repo.git`. El panel genera una **deploy key**. Cópiala desde la página del sitio y agrégala en GitHub (*tu repo → Settings → Deploy keys → Add deploy key*), sin marcar "Allow write access".
   - Público: `https://github.com/usuario/repo.git`.
3. **Dominios:** uno por línea. Pueden ser el dominio principal, `www` y cualquier subdominio. Cada uno necesita un registro DNS **A** apuntando al servidor.
   Con **"El primer dominio es el principal"** activado, los demás (`www`, un subdominio antiguo, etc.) responden con una redirección **301** al principal, conservando la ruta. Ejemplo: `tienda.miempresa.cl/producto/5` → `miempresa.cl/producto/5`.
4. **Tipo:**
   - **PHP / Laravel:** usa la imagen [`serversideup/php`](https://serversideup.net/open-source/docker-php/) (nginx + PHP-FPM).
     Elige la versión de PHP y agrega extensiones si las necesitas (`intl`, `gd`, `imagick`, etc.).
     Si el repo tiene `composer.json`, se ejecuta `composer install --no-dev`. Si tiene `package.json`, se ejecuta `npm run build` (opcional).
   - **Estático:** HTML/CSS/JS servido con nginx.
   - **Dockerfile propio:** usa el `Dockerfile` de la raíz del repo. Debes indicar el puerto interno.

   En PHP / Laravel y Estático el repo **no necesita Dockerfile** (ni docker-compose): world genera uno en cada deploy (`Dockerfile.world`, visible en el log) e ignora el que exista en el repo. Si el repo no trae `.dockerignore`, world agrega uno básico.
5. **Carpetas persistentes:** rutas del contenedor que se guardan en volúmenes de Docker y sobreviven a cada deploy. En Laravel: `/var/www/html/storage` (archivos subidos, logs, sesiones en archivo). Al eliminar un sitio sus volúmenes se conservan; para borrarlos: `docker volume ls` y `docker volume rm <nombre>`.
6. **Cron:** comando que el panel ejecuta **cada minuto dentro del contenedor**. En Laravel: `php artisan schedule:run`, y las tareas se definen en `routes/console.php`. La página del sitio muestra la última ejecución, su código de salida y su salida. En los sitios PHP, world activa para el cron la caché de PHP en archivos (opcache), para no recompilar el framework en cada ejecución.
7. **Variables de ambiente:** pega tu `.env` de producción. Se guardan cifradas en el servidor.
8. Presiona **Deploy** y sigue el log en vivo.

Cada deploy **construye una imagen nueva, levanta el contenedor nuevo, verifica que arranque y recién entonces retira el anterior**.
Si el contenedor nuevo falla, el sitio sigue funcionando con la versión anterior y el log muestra las últimas líneas del error.

Los deploys se hacen **de a uno, en orden de llegada** (manuales, automáticos y "Actualizar PHP"): varios builds a la vez agotan la CPU de un servidor chico. Los demás quedan **en cola**, y siguen en ella si el panel se reinicia. Cada deploy tiene 30 minutos como máximo, contados desde que empieza.

### Notas para Laravel

- Define `APP_KEY`, `APP_URL=https://tudominio.cl` y `APP_ENV=production` en las variables de ambiente.
- La opción **"ejecutar migraciones y cachés al iniciar"** corre `migrate --force` y `optimize` en cada arranque. Actívala solo cuando la base de datos ya esté configurada.
- Por defecto se usa `LOG_CHANNEL=stderr`, así los errores aparecen en **Ver logs** del panel. Puedes cambiarlo en las variables.
- El tráfico llega a través de Traefik (proxy). Para que Laravel genere URLs `https://`, confía en el proxy. En Laravel 11 y versiones posteriores, en `bootstrap/app.php`:
  ```php
  ->withMiddleware(function (Middleware $middleware) {
      $middleware->trustProxies(at: '*');
  })
  ```

### Consola

En la página del sitio, **Consola** abre una terminal dentro del contenedor activo, directo en el navegador: `php artisan`, `composer`, `ls`, `tail -f storage/logs/...`, etc.

- Por defecto entra con el usuario de la imagen (en PHP/Laravel: `www-data`). **Abrir como root** sirve para tareas de sistema.
- Los cambios en archivos fuera de las carpetas persistentes se pierden en el próximo deploy.
- Solo la pueden abrir usuarios con sesión iniciada (y 2FA si está activo). Cada apertura y cierre queda en el log del panel (`journalctl -u world | grep consola`).
- La sesión se cierra sola a las 4 horas.

## Actualizaciones del panel

El servidor revisa este repositorio cada minuto (`world-update.timer`). Hay dos modos, que se eligen con `WORLD_AUTO_UPDATE` en `/etc/world/world.env`:

- **`on`** (por defecto): si hay commits nuevos en la rama configurada,
  1. descarga los cambios y recompila;
  2. reemplaza el binario y reinicia el panel;
  3. si el panel nuevo no responde, **vuelve a la versión anterior** y no reintenta ese commit.
- **`off`**: solo revisa. Si hay una versión nueva, el panel lo muestra en el inicio (en *Actualizaciones del panel*), pero no la aplica hasta que tú lo decidas.

**Por qué podrías querer `off`:** el panel controla Docker, lo que equivale a acceso root al servidor. Con `on`, cualquier cambio que llegue a la rama, sea un error o un cambio malicioso (por ejemplo, si la cuenta del repositorio fuera comprometida), se ejecuta en tu servidor en menos de un minuto. Con `off`, nada se aplica sin que lo revises. A cambio, las correcciones también llegan solo cuando las aplicas.

Para cambiar el modo:

```bash
sudo bash /opt/world/scripts/install.sh --auto-update off
```

O edita `WORLD_AUTO_UPDATE` en `/etc/world/world.env`: no hace falta reiniciar, se lee en cada revisión.

Con `off`, para revisar y aplicar una versión nueva:

```bash
git -C /opt/world fetch && git -C /opt/world log --stat HEAD..origin/main
```

```bash
sudo /opt/world/scripts/update.sh --now
```

Los sitios **no se reinician** cuando se actualiza el panel: siguen corriendo en sus contenedores.

La rama que sigue el auto-update se define en `/etc/world/world.env` (`WORLD_BRANCH`). Para un servidor de producción conviene usar una rama `stable`. Otra opción es seguir tu propio fork del repositorio, en el que tú decides qué cambios entran.

Para reintentar una versión que falló o recompilar sin cambios:

```bash
sudo /opt/world/scripts/update.sh --force
```

Para ver el historial de actualizaciones:

```bash
sudo journalctl -u world-update -n 50
```

## Deploy automático de los sitios

En cada sitio puedes activar **"Deploy automático"**. Con eso, el panel consulta la rama cada minuto con `git ls-remote`, que solo pregunta por el último commit sin descargar el repositorio. Si hay un commit nuevo, hace el deploy solo. Así, publicar un cambio es simplemente hacer `git push`.

- Un commit cuyo deploy **falló no se reintenta** en bucle: el sitio sigue con la versión anterior hasta el siguiente commit, o hasta que presiones Deploy.
- Si el deploy falla antes de clonar (por ejemplo, porque falta la deploy key), se reintenta como máximo cada 10 minutos.
- En la tabla de deploys del sitio, la columna **Origen** indica si fue manual o automático.

## Monitoreo de recursos

Cada 30 segundos el panel mide el servidor y cada contenedor:

- **Servidor**: CPU, RAM, swap, disco y carga, leídos de `/proc`.
- **Sitios y servicios** (Traefik y Stalwart): CPU, RAM frente a su límite, red, reinicios y procesos terminados por falta de memoria (OOM). Los datos vienen de la API de estadísticas de Docker y del cgroup del contenedor.

Dónde verlo:

- **Dashboard**: barras del servidor, que se actualizan solas, y columnas de CPU y RAM por sitio con un minigráfico de las últimas 24 h. La tabla se ordena haciendo clic en el encabezado.
- **Monitoreo** (menú superior): historial del servidor (24 h, 7 días o 30 días) y una tabla con todos los sitios y servicios.
- **Disco por sitio** (en Monitoreo y en la página de cada sitio): carpetas persistentes, backups, lo que escribió el contenedor y el tamaño de su imagen, más los totales de Docker (imágenes, caché de build, volúmenes sin usar). Se mide cada 30 min.
- **Limpieza automática:** cada hora world recorta la caché de build de Docker a 10 GB (crece con cada deploy) y borra las imágenes sin nombre que dejan los builds. Nunca borra volúmenes, backups ni las 2 versiones guardadas de cada sitio. También hay un botón "Limpiar caché".
- **Página del sitio**: gráficos de CPU, RAM y red, con la línea del límite del sitio y marcas en cada deploy.

La CPU se muestra en **% del servidor completo**: 100 % significa todas las vCPU ocupadas. Si un sitio tiene un límite de CPU, su línea aparece en el gráfico. La **CPU retenida por el proveedor** (*steal*) se mide aparte: en planes con CPU por ráfagas, como Lightsail, aparece al agotar la reserva y hace más lentos a todos los sitios. Si promedia 10 % o más durante 10 minutos, el panel lo avisa en el resumen de problemas. Las muestras se guardan en SQLite: detalle por minuto durante 48 h y resumen cada 15 min durante 30 días. Los gráficos son SVG generados por el panel, sin librerías externas.

## Monitoreo: `/health`

El panel expone `https://tu-panel/health` (sin login) con el estado de los procesos periódicos:

```json
{"version":"9557927","ok":true,
 "auto_deploy":{"seconds_ago":12,"ok":true},
 "self_update":{"seconds_ago":40,"ok":true},
 "site_cron":{"seconds_ago":3,"ok":true}}
```

`site_cron` indica que el ciclo de cron de los sitios está corriendo. El resultado de cada sitio (código de salida y salida) se ve en la página del sitio.

Responde **HTTP 503** si alguno lleva varios minutos sin correr. Puedes apuntar un monitor externo gratuito (por ejemplo UptimeRobot) a esa URL para que te avise. El mismo estado aparece en el dashboard del panel.

## Correo (Stalwart)

En **Ajustes → Correo** se activa un servidor de correo [Stalwart](https://stalw.art)
(contenedor `world-stalwart`, versión fija, límite de 1 GB de RAM) que atiende todos los dominios.
Los dominios y buzones se administran en la sección **Correo** del panel (la fuente de verdad es Stalwart, vía su API JMAP):

- **Dominios:** al agregarlo, Stalwart crea su certificado (DNS-01 en Cloudflare) y sus llaves DKIM. Hay dos modos:
  - *Migración:* el correo sigue llegando al servidor actual; solo se publica el DKIM. Sirve para crear los buzones y copiar los correos antes del corte.
  - *Activo:* Stalwart publica el MX hacia este servidor (el corte). Se cambia con un botón y confirmación.
  - El detalle del dominio verifica en el DNS público (1.1.1.1) los registros MX, SPF, DKIM, DMARC y de autoconfiguración. El SPF y el DMARC no se publican solos: se combinan a mano con los que ya existan.
- **Buzones:** crear (la contraseña se genera y se muestra una sola vez), cuota, alias, correo de respaldo, contraseña nueva y eliminar.
- **Correo de respaldo:** otra dirección de la persona (no puede ser el mismo buzón ni uno de sus alias). Es para el *olvidé mi contraseña* del webmail. Stalwart no tiene un campo para esto, así que lo guarda world (tabla `mail_recovery`); se borra al eliminar el buzón o el dominio.
- **Olvidé mi contraseña (API interna para el webmail):** el webmail pide un enlace a world, lo envía al correo de respaldo y, cuando la persona confirma, world genera la contraseña nueva, la cambia en Stalwart y se la devuelve al webmail para mostrarla una vez. Las credenciales de Stalwart nunca salen de world.
  - Se activa con `sudo world mail-api-token`, que muestra el token una sola vez; va en la variable `WORLD_API_TOKEN` del sitio del webmail. `--off` la desactiva.
  - Endpoints (`POST`, JSON, `Authorization: Bearer <token>`), en `http://<gateway de la red Docker>:9000`:
    - `/internal/mail/recovery/request` `{email, client_ip}` → `{status: "ok", recovery, code, expires_at}` o `{status: "no_recovery"}` (buzón inexistente o sin respaldo); `429` si ya se pidieron 3 enlaces en la última hora.
    - `/internal/mail/recovery/check` `{code}` → `{status: "valid", email, expires_at}` o `410 {status: "expired"}`. No consume el enlace.
    - `/internal/mail/recovery/confirm` `{code, client_ip}` → `{status: "ok", email, password}`, `410` si venció o ya se usó, `502` si Stalwart falló (el enlace sigue sirviendo).
  - El enlace dura 1 hora y sirve una sola vez. Pedir otro anula el anterior, y también lo anulan cambiar el correo de respaldo o la contraseña desde el panel. world guarda solo el hash del código.
  - Solo responde a contenedores del servidor (o en local): por Traefik o desde internet da `404`.
- Las acciones delicadas (eliminar, cambiar el MX, cambiar contraseñas) piden confirmación con SweetAlert2 (`data-confirm` en el formulario, ver `static/confirm.js`).

- Publica los puertos `25`, `465`, `587` y `993`: ábrelos en el firewall de Lightsail (IPv4 e IPv6).
- El nombre del servidor (ej: `mx.miempresa.cl`) necesita un registro A a la IP (nube gris en Cloudflare) y el **DNS inverso (PTR)** de la IP con ese mismo nombre. En Lightsail, el PTR y el desbloqueo del puerto 25 de salida se piden a AWS con el formulario *Request to remove email sending limitations*.
- Los secretos (llaves del bucket, token de Cloudflare, contraseña del administrador) se guardan cifrados y se pasan al contenedor como variables de ambiente.
- El HTTP de Stalwart (JMAP, administración) no se publica: queda en la red Docker `world` (`http://world-stalwart:8080`). Para usar su consola web:
  1. En el servidor, mira la IP interna del contenedor:
     ```bash
     sudo docker inspect -f '{{.NetworkSettings.Networks.world.IPAddress}}' world-stalwart
     ```
  2. Desde tu computador, abre un túnel SSH con esa IP (ej: `172.18.0.5`) y entra a `http://localhost:8080/admin` con el usuario `admin`:
     ```bash
     ssh -L 8080:172.18.0.5:8080 ubuntu@IP-DEL-SERVIDOR
     ```
- Desactivar el correo quita el contenedor pero **conserva los datos** (volumen `world-stalwart-data`).

## Comandos útiles

| Qué | Comando |
|---|---|
| Logs del panel en vivo | `sudo journalctl -u world -f` |
| Estado del panel | `sudo systemctl status world` |
| Reiniciar el panel | `sudo systemctl restart world` |
| Agregar un usuario del panel | `sudo world add-user persona@email.cl` |
| Listar usuarios | `sudo world list-users` |
| Eliminar un usuario | `sudo world delete-user persona@email.cl` |
| Recuperar contraseña | `sudo world reset-password tu@email.cl` |
| Desactivar 2FA (teléfono perdido) | `sudo world disable-2fa tu@email.cl` |
| Token del webmail para "olvidé mi contraseña" | `sudo world mail-api-token` (desactivar: `--off`) |
| IP autorizada para entrar por `IP:9000` (sin dominio) | `sudo world allow-ip 203.0.113.10` (ver: `sudo world allow-ip`) |
| Cambiar el puerto del panel | `sudo bash /opt/world/scripts/install.sh --port 8443` |
| Aplicar una versión nueva (con auto-update `off`) | `sudo /opt/world/scripts/update.sh --now` |
| Activar o desactivar el auto-update | `sudo bash /opt/world/scripts/install.sh --auto-update off` |
| Versión instalada | `world version` |
| Contenedores | `sudo docker ps` |

## Dónde se guardan los datos

| Ruta | Contenido |
|---|---|
| `/var/lib/world/world.db` | Base de datos del panel (SQLite): usuarios, sitios, deploys |
| `/var/lib/world/secret.key` | Llave que cifra variables de ambiente y deploy keys. **Respáldala junto con la base de datos** |
| `/var/lib/world/deployments/` | Logs de cada deploy |
| `/var/lib/world/audit/` | Bitácora de auditoría: un CSV por día (`AAAA/MM/AAAA-MM-DD.csv`), se guarda 2 años |
| `/var/lib/world/traefik/` | Configuración de Traefik y certificados SSL |
| `/etc/world/world.env` | Configuración del servicio (puerto, rutas, rama) |

**Respaldos:** lo más simple es activar **snapshots automáticos** de la instancia en Lightsail.

## Cifrado de respaldos

En **Ajustes → Respaldos** se activa el cifrado de los respaldos de las bases ([age](https://age-encryption.org), formato estándar). Está desactivado hasta que lo actives.

- **Activar:** world genera una llave y la muestra una vez para copiarla o descargarla (`.txt`). Hay que marcar que se guardó antes de activarla. Desde ahí, los respaldos nuevos de todos los sitios se cifran antes de guardarse en el disco y en el bucket (`sitio-AAAAMMDD-HHMMSS.sql.gz.age`); los anteriores quedan como estaban.
- **Día a día no cambia nada:** respaldar y restaurar funcionan igual; world descifra solo, a un archivo temporal que borra al terminar.
- **Ver la llave otra vez** pide la contraseña y el código 2FA, y queda en la auditoría. Es lo único que pide 2FA.
- **Llavero:** puede haber varias llaves; una cifra los respaldos nuevos y las demás sirven para abrir los antiguos. Una llave que usa algún respaldo de la lista no se puede quitar.
- **Cambiar de servidor:** en el world nuevo agrega el mismo bucket, importa la llave en *Ajustes → Respaldos* y, en los respaldos del sitio, usa **Buscar respaldos en el bucket** (eliges la carpeta, aunque el sitio tenga otro nombre). Los encontrados se restauran sobre la base que usa el sitio y la retención no los borra.
- **Sin world:** con `age` instalado, en cualquier equipo:

  ```
  age -d -i llave.txt sitio-20261214-030000.sql.gz.age | gunzip > sitio.sql
  ```

## Auditoría

El menú **Auditoría** muestra todo lo que se hizo en el panel (quién, cuándo, desde qué IP, sobre qué sitio, base o buzón, y si resultó) y lo que world hizo solo (respaldos programados, auto-deploys, crons que fallaron, el "olvidé mi contraseña" del webmail). Se filtra por fechas, resultado y texto; se descarga en CSV o se imprime / guarda como PDF desde el navegador.

- **Un archivo por día** (hora de Chile) en `/var/lib/world/audit/`, en CSV separado por **punto y coma**: Excel en español lo abre con doble clic.
- **No guarda contraseñas ni el contenido de los registros** que se editan o eliminan: solo dónde, cuánto y el resultado.
- **Cadena de hashes:** cada línea lleva el hash de la anterior. Si alguien edita o borra líneas a mano, la página las marca como **alteradas**.
- **Retención de 2 años** en el servidor; los archivos más antiguos se borran solos.
- **Copia diaria a un bucket** (opcional, en la misma página): pasada la medianoche se sube el archivo del día anterior a `world-audit/AAAA/MM/`. Es la protección real si alguien entra al servidor, porque ahí no puede reescribirlo. La retención en el bucket la define el propio bucket.

## Gobierno de datos

Qué datos guarda world, quién responde por ellos, retención, trazabilidad y límites: ver [docs/gobierno-de-datos.md](docs/gobierno-de-datos.md).

## Seguridad

**Alcance**

World es una plataforma de administración, aprovisionamiento y despliegue de aplicaciones. Su responsabilidad de seguridad comprende la protección de su propia interfaz web y endpoints, la autenticación y las sesiones, la gestión de secretos, la construcción y ejecución de los contenedores y la separación entre sitios.

La seguridad interna, integridad y protección de las aplicaciones desplegadas corresponde a sus respectivos propietarios. World proporciona el entorno de ejecución y los mecanismos de aislamiento disponibles, pero no garantiza la ausencia de vulnerabilidades en el software de terceros. Esto incluye, por ejemplo:

- mantener actualizados el código y las dependencias de la aplicación;
- su configuración de producción (por ejemplo, `APP_DEBUG=false` en Laravel);
- el control de acceso y la validación de datos dentro de la aplicación;
- las credenciales que la aplicación usa.

**Aislamiento entre sitios:** cada sitio corre en su propio contenedor Docker, con límites de memoria y CPU y sus propias carpetas persistentes. Los contenedores comparten el kernel del servidor y la red interna de world, por lo que un sitio puede conectarse por red a otro. No equivale a usar máquinas separadas: las aplicaciones con requisitos de aislamiento estrictos deberían ir en un servidor propio.

El panel controla Docker, lo que equivale a acceso root al servidor. Usa una contraseña fuerte y **activa 2FA**.

**Lo que tú debes hacer**

- Decidir si el panel se actualiza solo (`WORLD_AUTO_UPDATE=on`, por defecto) o solo cuando tú lo apliques (`off`). Ver [Actualizaciones del panel](#actualizaciones-del-panel).
- Activar 2FA en **Perfil** y, desde **Seguridad**, exigirlo a todos los usuarios.
- Configurar el dominio del panel y cerrar el puerto `9000` en el firewall.
- Limitar el SSH (`TCP 22`) a tus IPs en el firewall de Lightsail.
- Si usas Cloudflare, activar el proxy (nube naranja) en el dominio del panel.

**Acceso al panel**

- **Instalación inicial:** para crear el administrador se pide el código de instalación que muestra el instalador, así nadie se adelanta si encuentra el panel antes que tú.
- **Acceso directo por `IP:9000`** (HTTP sin cifrar):
  - mientras el dominio no funcione con HTTPS, solo se permite desde las IPs autorizadas (`sudo world allow-ip`); el instalador autoriza la tuya;
  - cuando el dominio ya responde con un certificado válido, todo acceso directo se redirige a `https://dominio`, aunque el puerto siga abierto;
  - el túnel SSH (`ssh -L 9000:127.0.0.1:9000 ubuntu@IP-DEL-SERVIDOR`) siempre funciona.
- **Contenedores:** las conexiones desde las redes internas (otros contenedores, la red privada) se rechazan, salvo la de Traefik y la API interna del webmail (`/internal/`, con su propio token). La IP real del visitante (`X-Forwarded-For`) solo se acepta si la conexión viene de Traefik.

**Login y sesiones**

- **Contraseñas** guardadas con bcrypt. Las verificaciones se hacen de a pocas a la vez, para que un ataque masivo no copie la CPU, y el tiempo de respuesta es igual exista o no el usuario.
- **Intentos fallidos** limitados por IP (en IPv6, por red /64) y por cuenta (frena ataques repartidos en muchas IPs). Los códigos 2FA incorrectos también tienen límite, y un código ya usado no sirve dos veces.
- **2FA (TOTP):** compatible con cualquier app de autenticación. Se puede exigir a todos los usuarios; quien no lo tenga debe activarlo antes de usar el panel.
- **Sesiones:** cookie `HttpOnly`, `SameSite=Lax` y `Secure` en HTTPS. En la base de datos se guarda solo un hash del token y duran 7 días.
- **Sesiones activas** con su IP, navegador y última actividad. Puedes cerrar una o todas las demás desde **Seguridad**.
- **Historial de accesos** (correctos, fallidos y bloqueados), con alerta en el panel cuando alguien entra desde una IP nueva.

**Aplicación web**

- Token CSRF en todos los formularios y acciones, incluida la consola web, que además exige el mismo origen y deja registro de cada apertura.
- Cabeceras de seguridad: `Content-Security-Policy` estricta (solo scripts y estilos propios), `X-Frame-Options: DENY`, `nosniff` y `Referrer-Policy`.
- La versión instalada no se muestra públicamente (solo a peticiones desde el propio servidor).
- Las eliminaciones y acciones difíciles de revertir piden confirmación.

**Datos**

- Las variables de ambiente, deploy keys y demás credenciales (bases de datos, buckets, correo, backups) se guardan cifradas (AES-256-GCM) con la llave de `/var/lib/world/secret.key`.
- Los datos del panel (`/var/lib/world`) solo los puede leer root.

**Dependencias**

- Pocas dependencias: la biblioteca estándar de Go, más SQLite (`modernc.org/sqlite`, sin CGO), el driver de MySQL, `golang.org/x/crypto`, un WebSocket y un generador de QR.
- Las librerías del navegador (htmx, SweetAlert2 y xterm.js) van incluidas en el binario: no se cargan desde CDN ni de terceros.
- El CI revisa en cada cambio las vulnerabilidades conocidas de las dependencias y de Go con [`govulncheck`](https://go.dev/doc/tutorial/govulncheck), que solo avisa de las que afectan código que world usa de verdad. Para revisarlo a mano: `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`.

## Desinstalar

```bash
sudo systemctl disable --now world world-update.timer
```

```bash
sudo docker rm -f world-traefik $(sudo docker ps -aq --filter label=world.site)
```

```bash
sudo rm -rf /etc/systemd/system/world*.service /etc/systemd/system/world-update.timer /usr/local/bin/world* /etc/world /var/lib/world /opt/world
```

## Hoja de ruta

- [x] **Fase 1:** instalador, auto-update, login con 2FA, sitios desde GitHub, dominios y subdominios con SSL, variables de ambiente, límites de RAM/CPU y logs
- [x] **Deploy automático por sitio** (revisión de la rama cada minuto) y endpoint `/health`
- [x] **Carpetas persistentes**, **cron por sitio** (`schedule:run`) y **redirección de alias** al dominio principal
- [x] **Consola web** dentro de los contenedores (xterm.js)
- [ ] **Fase 2:** comandos de release (migraciones, seeders), rollback, workers de colas, archivos de llaves y assets compartidos
- [ ] **Correo propio con Stalwart:** un solo servidor multi-dominio (SMTP, IMAP, JMAP) con adjuntos en un bucket S3, certificados por DNS-01 (Cloudflare) y envío directo
  - [x] Contenedor `world-stalwart` administrado por el panel (Ajustes → Correo) y estado en `/health`
  - [x] Sección "Correo": dominios (modo migración/activo, verificación DNS) y buzones (cuota, alias, contraseñas)
  - [ ] Aplicar desde world la configuración base de Stalwart (bucket, puerto 587, certificados), hoy hecha a mano por la API
  - [ ] Estado del correo: cola de salida, rebotes y uso del bucket; reenvíos
- [ ] **Fase 3:** crons HTTP hacia APIs con historial, y bases de datos y usuarios en MySQL/MariaDB (RDS) desde el panel
- [ ] **Fase 4:** monitoreo, caídas, alertas y recomendaciones
  - [x] Monitoreo de recursos del servidor y por sitio (CPU, RAM, disco, red, reinicios, OOM) con historial de 30 días
  - [ ] Registro de caídas con diagnóstico, alertas (email/Telegram) y recomendaciones de recursos

## Desarrollo

Requiere Go 1.27 o superior.

```bash
go test ./...
```

```bash
WORLD_DATA_DIR=./data WORLD_LISTEN=127.0.0.1:9000 go run ./cmd/world
```

Sin Docker local, la interfaz funciona igual. Las acciones que usan Docker muestran un error de conexión.
