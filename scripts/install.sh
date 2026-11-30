#!/usr/bin/env bash
# Instalador de world para Ubuntu 24.04 LTS (también funciona en 22.04).
# Uso (desde la carpeta del repo clonado):  sudo ./scripts/install.sh [--port 9000] [--auto-update on|off]
# Se puede volver a ejecutar sin problemas: solo completa lo que falte.
#   --port N              puerto del panel (por defecto 9000). En una instalación existente lo cambia.
#   --auto-update on|off  on (por defecto): el panel se actualiza solo desde el repositorio.
#                         off: solo avisa de versiones nuevas; se aplican a mano (update.sh --now).
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DATA_DIR="/var/lib/world"
ENV_FILE="/etc/world/world.env"
PORT="9000"

step() { printf '\n\033[1;34m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m[!] %s\033[0m\n' "$*"; }

WANT_PORT=""
WANT_AUTO=""
while [ $# -gt 0 ]; do
  case "$1" in
    --port)
      [ $# -ge 2 ] || { echo "Falta el número de puerto: --port 8443"; exit 1; }
      WANT_PORT="$2"; shift 2 ;;
    --port=*) WANT_PORT="${1#--port=}"; shift ;;
    --auto-update)
      [ $# -ge 2 ] || { echo "Indica on u off: --auto-update off"; exit 1; }
      WANT_AUTO="$2"; shift 2 ;;
    --auto-update=*) WANT_AUTO="${1#--auto-update=}"; shift ;;
    -h|--help) sed -n '2,8p' "$0"; exit 0 ;;
    *) echo "Opción desconocida: $1  (uso: sudo ./scripts/install.sh [--port 9000] [--auto-update on|off])"; exit 1 ;;
  esac
done
case "$WANT_AUTO" in
  ""|on|off) ;;
  *) echo "--auto-update debe ser on u off (no \"$WANT_AUTO\")."; exit 1 ;;
esac
if [ -n "$WANT_PORT" ]; then
  if ! [[ "$WANT_PORT" =~ ^[0-9]+$ ]] || [ "$WANT_PORT" -lt 1 ] || [ "$WANT_PORT" -gt 65535 ]; then
    echo "Puerto inválido: $WANT_PORT (debe ser un número entre 1 y 65535)."
    exit 1
  fi
  case "$WANT_PORT" in
    80|443|25|465|587|993)
      echo "El puerto $WANT_PORT lo usan Traefik o el correo; elige otro (ej: 9000, 8443)."
      exit 1 ;;
  esac
  PORT="$WANT_PORT"
fi

if [ "$(id -u)" -ne 0 ]; then
  echo "Ejecuta el instalador con sudo:  sudo ./scripts/install.sh"
  exit 1
fi
# shellcheck disable=SC1091
. /etc/os-release
if [ "${ID:-}" != "ubuntu" ]; then
  warn "Este instalador está pensado para Ubuntu (detectado: ${PRETTY_NAME:-desconocido}). Continúo igual."
fi

step "Paquetes base"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq ca-certificates curl git >/dev/null

step "Docker"
if ! command -v docker >/dev/null 2>&1; then
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu ${UBUNTU_CODENAME:-$VERSION_CODENAME} stable" \
    > /etc/apt/sources.list.d/docker.list
  apt-get update -qq
  apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin >/dev/null
  echo "Docker instalado: $(docker --version)"
else
  echo "Docker ya estaba instalado: $(docker --version)"
fi

# Rotación de logs: sin esto, un sitio con muchos errores puede llenar el disco.
if [ ! -f /etc/docker/daemon.json ]; then
  mkdir -p /etc/docker
  cat > /etc/docker/daemon.json <<'JSON'
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "3" }
}
JSON
  systemctl restart docker
  echo "Rotación de logs de Docker configurada."
elif ! grep -q '"max-size"' /etc/docker/daemon.json; then
  warn "/etc/docker/daemon.json ya existe y no define rotación de logs. Revisa que tenga log-opts max-size/max-file."
fi
systemctl enable --now docker >/dev/null

step "Memoria swap"
mem_mb=$(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo)
if [ "$mem_mb" -lt 2048 ] && [ -z "$(swapon --show --noheadings)" ]; then
  fallocate -l 2G /swapfile && chmod 600 /swapfile && mkswap /swapfile >/dev/null && swapon /swapfile
  grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab
  echo "Creado swap de 2 GB (el servidor tiene ${mem_mb} MB de RAM)."
else
  swap_size="$(swapon --show --noheadings | awk '{print $3}' | head -1)"
  echo "RAM: ${mem_mb} MB. Swap: ${swap_size:-sin swap (no es necesario con 2 GB o más)}"
fi
if [ "$mem_mb" -lt 1800 ]; then
  warn "Con menos de 2 GB de RAM habrá espacio para pocos sitios. Recomendado: 2 GB o más."
fi

step "Puertos 80 y 443"
for p in 80 443; do
  if ss -ltnH "sport = :$p" | grep -q . && ! docker ps --format '{{.Names}}' | grep -qx world-traefik; then
    warn "El puerto $p ya está en uso por otro programa (¿nginx o apache?). Traefik no podrá iniciar hasta liberarlo:"
    ss -ltnpH "sport = :$p" || true
  fi
done

step "Configuración"
git config --system --get-all safe.directory 2>/dev/null | grep -qx "$REPO_DIR" \
  || git config --system --add safe.directory "$REPO_DIR"
mkdir -p "$DATA_DIR" /etc/world
chmod 700 "$DATA_DIR"
if [ ! -f "$ENV_FILE" ]; then
  branch="$(git -C "$REPO_DIR" rev-parse --abbrev-ref HEAD 2>/dev/null || echo main)"
  cat > "$ENV_FILE" <<EOF
# Configuración de world (se lee al iniciar el servicio: sudo systemctl restart world)
WORLD_LISTEN=:$PORT
WORLD_DATA_DIR=$DATA_DIR
WORLD_REPO_DIR=$REPO_DIR
# Rama que sigue el auto-update
WORLD_BRANCH=$branch
# on: el panel se actualiza solo desde el repositorio. off: solo avisa; se aplica con update.sh --now
WORLD_AUTO_UPDATE=${WANT_AUTO:-on}
EOF
  chmod 600 "$ENV_FILE"
  echo "Creado $ENV_FILE"
elif [ -n "$WANT_PORT" ]; then
  # Cambia solo el puerto (conserva la dirección, ej: 127.0.0.1:9000 -> 127.0.0.1:8443).
  listen="$(grep -E '^WORLD_LISTEN=' "$ENV_FILE" | tail -n1 | cut -d= -f2- || true)"
  host="${listen%:*}"
  [ "$host" = "$listen" ] && host=""
  if grep -qE '^WORLD_LISTEN=' "$ENV_FILE"; then
    sed -i -E "s|^WORLD_LISTEN=.*|WORLD_LISTEN=$host:$PORT|" "$ENV_FILE"
  else
    echo "WORLD_LISTEN=:$PORT" >> "$ENV_FILE"
  fi
  echo "$ENV_FILE: puerto del panel = $PORT"
else
  echo "$ENV_FILE ya existe (no se modifica)."
  PORT="$(grep -E '^WORLD_LISTEN=' "$ENV_FILE" | tail -n1 | sed 's/.*://' || true)"
  PORT="${PORT:-9000}"
fi

if [ -n "$WANT_AUTO" ]; then
  if grep -qE '^WORLD_AUTO_UPDATE=' "$ENV_FILE"; then
    sed -i -E "s|^WORLD_AUTO_UPDATE=.*|WORLD_AUTO_UPDATE=$WANT_AUTO|" "$ENV_FILE"
  else
    {
      echo "# on: el panel se actualiza solo desde el repositorio. off: solo avisa; se aplica con update.sh --now"
      echo "WORLD_AUTO_UPDATE=$WANT_AUTO"
    } >> "$ENV_FILE"
  fi
  echo "$ENV_FILE: auto-update = $WANT_AUTO"
fi
AUTO_MODE="$(grep -E '^WORLD_AUTO_UPDATE=' "$ENV_FILE" | tail -n1 | cut -d= -f2- || true)"
AUTO_MODE="${AUTO_MODE:-on}"

# El puerto debe estar libre (o ser del propio world, si ya estaba instalado).
if ss -ltnpH "sport = :$PORT" 2>/dev/null | grep -v '"world"' | grep -q .; then
  warn "El puerto $PORT ya lo usa otro programa; el panel no podría iniciar:"
  ss -ltnpH "sport = :$PORT" || true
  echo "Libéralo o elige otro:  sudo ./scripts/install.sh --port 8443"
  exit 1
fi

step "Compilando world (en un contenedor, puede tardar 1–3 minutos la primera vez)"
bash "$REPO_DIR/scripts/build.sh"
install -m 0755 "$REPO_DIR/.build/world" /usr/local/bin/world

step "Servicios systemd"
install -m 0644 "$REPO_DIR/deploy/systemd/world.service" /etc/systemd/system/world.service
install -m 0644 "$REPO_DIR/deploy/systemd/world-update.service" /etc/systemd/system/world-update.service
install -m 0644 "$REPO_DIR/deploy/systemd/world-update.timer" /etc/systemd/system/world-update.timer
sed -i "s#@REPO_DIR@#$REPO_DIR#g" /etc/systemd/system/world-update.service
chmod +x "$REPO_DIR/scripts/"*.sh
systemctl daemon-reload
systemctl enable world >/dev/null 2>&1
systemctl restart world
systemctl enable --now world-update.timer >/dev/null 2>&1

ok=""
for _ in $(seq 1 20); do
  if curl -fsS "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then ok=1; break; fi
  sleep 1
done
if [ -z "$ok" ]; then
  warn "El panel no respondió. Revisa los logs con:  sudo journalctl -u world -n 50"
  exit 1
fi

ip="$(curl -fsS --max-time 5 https://checkip.amazonaws.com 2>/dev/null || hostname -I | awk '{print $1}')"
ip="$(echo "$ip" | tr -d '[:space:]')"
token=""
[ -f "$DATA_DIR/setup-token" ] && token="$(cat "$DATA_DIR/setup-token")"

# IP desde la que se conectó quien instala (por SSH). sudo borra SSH_CLIENT del ambiente, así que
# también se busca en los procesos padre y en `who -m`.
ssh_ip() {
  local v="${SSH_CLIENT:-${SSH_CONNECTION:-}}" pid=$$ ppid
  while [ -z "$v" ] && [ "${pid:-1}" -gt 1 ]; do
    ppid="$(awk '/^PPid:/{print $2}' "/proc/$pid/status" 2>/dev/null || true)"
    [ -n "$ppid" ] || break
    pid="$ppid"
    v="$(tr '\0' '\n' < "/proc/$pid/environ" 2>/dev/null | sed -n 's/^SSH_CLIENT=//p; s/^SSH_CONNECTION=//p' | head -n1 || true)"
  done
  v="${v%% *}"
  if [ -z "$v" ]; then
    v="$(who -m 2>/dev/null | sed -n 's/.*(\([^)]*\)).*/\1/p' | head -n1 || true)"
  fi
  # Solo una IP válida (who puede mostrar un nombre de host o ":0").
  if echo "$v" | grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$|^[0-9a-fA-F:]*:[0-9a-fA-F:]+$'; then
    echo "$v"
  fi
}

allow="$(/usr/local/bin/world allow-ip 2>/dev/null | sed -n 's/^Acceso directo permitido desde: //p' || true)"
admin_ip=""
if [ -z "$allow" ]; then
  admin_ip="$(ssh_ip)"
  if [ -n "$admin_ip" ] && /usr/local/bin/world allow-ip "$admin_ip" >/dev/null; then
    allow="$admin_ip"
  fi
fi

printf '\n\033[1;32m✓ world instalado (%s)\033[0m\n\n' "$(/usr/local/bin/world version)"
echo "  Panel:   http://$ip:$PORT"
if [ -n "$token" ]; then
  echo "  Código de instalación (para crear el administrador):  $token"
fi
if [ -n "$allow" ]; then
  echo "  Acceso por IP:$PORT permitido solo desde:  $allow"
else
  warn "No se pudo detectar tu IP: el panel por IP:$PORT queda abierto a cualquiera hasta configurar el dominio."
  echo "  Para limitarlo:  sudo world allow-ip TU-IP"
fi
cat <<EOF

  Si tu IP cambia:   sudo world allow-ip <nueva-ip>
  Sin abrir puertos (túnel SSH desde tu computador):
    ssh -L $PORT:127.0.0.1:$PORT ubuntu@$ip     y abre http://localhost:$PORT
  Cuando el dominio del panel funcione con HTTPS, el acceso por IP:$PORT se redirige a él.

  Recuerda abrir en el firewall de Lightsail (Networking → IPv4 Firewall):
    TCP 80, TCP 443 y TCP $PORT (este último solo hasta configurar el dominio del panel).

  Actualizaciones del panel: $(if [ "$AUTO_MODE" = "off" ]; then echo "manuales (el panel avisa cuando hay una versión nueva)"; else echo "automáticas desde el repositorio"; fi)
    Para cambiarlo:  sudo bash $REPO_DIR/scripts/install.sh --auto-update $(if [ "$AUTO_MODE" = "off" ]; then echo on; else echo off; fi)

  Comandos útiles:
    sudo journalctl -u world -f              logs del panel
    sudo $REPO_DIR/scripts/update.sh --now    aplicar la versión nueva (con auto-update off)
    sudo world reset-password <email>        recuperar acceso
    sudo world allow-ip <ip>                 IP autorizada para entrar por IP:puerto
EOF
