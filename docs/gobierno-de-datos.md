# Gobierno de datos en world

Este documento explica qué datos maneja world, quién responde por ellos y qué controles aplica sobre los datos que custodia. Sirve como referencia para revisiones internas, auditorías y para documentar el cumplimiento de cada sistema publicado con world. No es asesoría legal.

## 1. Alcance

world es un panel de administración de infraestructura: publica sitios en contenedores, administra sus bases de datos, respaldos, dominios y buzones de correo. Lo usa **el administrador del sistema**, igual que un cPanel.

Hay que distinguir dos tipos de datos:

| | Datos propios de world | Datos de los sistemas publicados |
|---|---|---|
| **Qué son** | Usuarios del panel, configuración de los sitios, credenciales, historial de accesos, bitácora de auditoría | Las bases de datos, archivos y correos de cada aplicación |
| **Quién decide sobre ellos** | El administrador de world | El propietario de cada sistema |
| **Qué hace world** | Los trata y los protege | Los **custodia**: los aloja, respalda y da acceso técnico al administrador, pero no decide para qué se usan |

world no recolecta datos de personas externas para sus propios fines. Los datos personales que aparecen en las bases, archivos o buzones pertenecen al sistema correspondiente, y su finalidad, base legal, consentimiento y atención de derechos son responsabilidad del propietario de ese sistema.

## 2. Modelo de acceso

- **Un solo perfil: administrador.** Todos los usuarios del panel son administradores completos. No hay roles ni permisos por sitio, porque el panel controla Docker, lo que equivale a acceso root al servidor, y un rol restringido no sería una barrera real.
- **Los usuarios se crean solo desde el servidor** (`sudo world add-user`), no desde el panel. Quien robe una sesión no puede crearse una cuenta propia.
- **Protección de la entrada:**
  - contraseñas con bcrypt;
  - 2FA (TOTP), que se puede exigir a todos;
  - límite de intentos por IP y por cuenta;
  - sesiones de 7 días que se pueden cerrar desde **Seguridad**;
  - acceso directo por IP restringido a IPs autorizadas mientras no haya HTTPS.
- **Acciones delicadas:** eliminar, restaurar, editar datos o ejecutar SQL que modifica datos piden confirmación explícita.

El detalle técnico está en la sección [Seguridad](../README.md#seguridad) del README.

## 3. Datos que world guarda

| Dato | Dónde | Protección |
|---|---|---|
| Correo y contraseña de los administradores | `world.db` | Contraseña con bcrypt |
| Secreto 2FA de los administradores | `world.db` | Solo legible por root |
| Variables de ambiente, deploy keys, credenciales de bases, buckets y correo | `world.db` | Cifradas con AES-256-GCM (`secret.key`) |
| Llaves de cifrado de respaldos | `world.db` | Cifradas con AES-256-GCM (`secret.key`) |
| Sesiones | `world.db` | Solo el hash del token |
| Historial de accesos (IP, navegador, resultado) | `world.db` | Solo legible por root |
| Correo de respaldo de cada buzón | `world.db` | Solo legible por root |
| Códigos del "olvidé mi contraseña" del webmail | `world.db` | Solo el hash del código |
| Bitácora de auditoría | `/var/lib/world/audit/` | Cadena de hashes; copia opcional a un bucket |
| Respaldos de las bases | Disco y/o bucket | Cifrado opcional con age |

**El correo de respaldo de los buzones** es el único dato personal de terceros que world guarda por sí mismo. Lo ingresa el administrador, se usa solo para el "olvidé mi contraseña" del webmail y se borra al eliminar el buzón o el dominio.

## 4. Minimización: lo que world no guarda

- **Contraseñas en texto plano:** ni las del panel, ni las de los buzones, ni las que se generan al recuperar una cuenta. Las que world genera se muestran una sola vez.
- **Valores de los datos en la auditoría:** al editar una celda o eliminar registros, la bitácora anota la tabla, la columna, el identificador del registro y el tamaño del valor anterior y del nuevo, pero no los valores.
- **Texto de las consultas SQL en la auditoría:** solo un resumen (base, cantidad y tipo de sentencias, resultado).
- **Llaves en la auditoría:** ver, importar o generar una llave queda registrado, pero la llave nunca se escribe.
- **Contenido del correo:** lo guarda Stalwart, no world.

## 5. Trazabilidad

La [bitácora de auditoría](../README.md#auditoría) registra:

- **Quién, cuándo, desde qué IP, qué acción, sobre qué objeto y con qué resultado**, para todo lo que se hace en el panel: sitios, bases, respaldos, correo, ajustes y consola.
- **Ingresos al panel**, correctos y fallidos.
- **Lo que world hace solo:** respaldos programados, restauraciones, auto-deploys, crons que fallan y el "olvidé mi contraseña" del webmail.
- **Descargas** de archivos, de respaldos y de la propia bitácora.

**Integridad:** cada línea incluye el hash de la anterior. Si alguien edita o borra una línea directamente en el servidor, la página de auditoría la marca como alterada. Como quien controla el servidor podría rehacer la cadena completa, la protección real es la **copia diaria a un bucket**, fuera del servidor.

**Exportación:** la bitácora se descarga en CSV o se imprime / guarda como PDF desde el panel, filtrada por fechas, resultado y texto.

## 6. Confidencialidad de los respaldos

- **Cifrado opcional con [age](https://age-encryption.org)**, un formato estándar. Se activa en *Ajustes → Respaldos* y cubre los respaldos en el disco y en el bucket.
- **La llave también queda en manos del administrador:** se muestra al activarla y se puede volver a ver con contraseña y 2FA. Con ella, los respaldos se abren sin world, en cualquier equipo.
- **Migración a otro servidor:** se importa la llave y se buscan los respaldos en el bucket.

Detalle en [Cifrado de respaldos](../README.md#cifrado-de-respaldos).

## 7. Retención

| Dato | Plazo | Quién lo define |
|---|---|---|
| Bitácora de auditoría | 2 años en el servidor | world |
| Copia de la bitácora en el bucket | Según el ciclo de vida del bucket | Administrador |
| Historial de accesos al panel | 180 días | world |
| Sesiones | 7 días, o hasta cerrarlas | world |
| Códigos de recuperación del webmail | 1 hora y un solo uso | world |
| Correo de respaldo de un buzón | Hasta eliminar el buzón o el dominio | Administrador |
| Respaldos de cada sitio | Cantidad de copias configurada por sitio (por defecto 7) | Propietario del sistema, a través del administrador |
| Respaldos encontrados en un bucket | No se borran por retención | Administrador |

Si un titular pide eliminar sus datos de un sistema, esos datos permanecen en los respaldos de ese sistema hasta que vencen. Definir ese plazo y comunicarlo es parte de la política de cada sistema; world solo lo aplica.

## 8. Responsabilidades

**world (la plataforma):**
- proteger el acceso al panel y sus credenciales;
- registrar lo que hace el administrador y lo que world hace solo;
- cifrar las credenciales que guarda y, si se activa, los respaldos;
- aplicar los plazos de retención configurados;
- aislar los sitios en contenedores separados.

**El administrador de world:**
- custodiar su contraseña, su 2FA y la llave de respaldos;
- configurar los respaldos de cada sitio según lo que defina su propietario;
- activar la copia de la auditoría a un bucket;
- revisar la auditoría y el historial de accesos;
- usar los accesos a los datos solo para tareas de administración.

**El propietario de cada sistema:**
- inventario y clasificación de sus datos personales;
- finalidad, base legal y consentimiento;
- atención de los derechos de los titulares (acceso, rectificación, supresión, oposición y portabilidad);
- control de acceso y auditoría dentro de su aplicación;
- calidad de los datos;
- plazos de retención, incluidos los de sus respaldos;
- contratos con proveedores y transferencias internacionales;
- gestión y notificación de incidentes.

## 9. Incidentes

Ante un incidente, world entrega evidencia para la investigación:

- **Auditoría:** qué se hizo, quién, cuándo y desde qué IP, con la verificación de integridad.
- **Historial de accesos:** ingresos correctos, fallidos y bloqueados, con alerta de IP nueva.
- **Sesiones activas:** para revisarlas y cerrarlas.

La notificación a los titulares y a la autoridad, y sus plazos, le corresponden al propietario del sistema afectado.

## 10. Limitaciones conocidas

- **El administrador ve todos los datos** de las bases y archivos que custodia; no hay enmascaramiento. Es consecuencia del modelo de un solo perfil.
- **Las exportaciones que se hacen en el navegador** ("Copiar para Excel" y "Descargar CSV" de los resultados SQL) no quedan en la auditoría, porque no pasan por el servidor. Sí queda la consulta que generó esos resultados.
- **Las ediciones hechas desde world no pasan por la aplicación:** no ejecutan sus validaciones, no actualizan campos como `updated_at` ni quedan en el historial de la aplicación. Solo quedan en la auditoría de world.
- **El secreto 2FA de los administradores** se guarda sin cifrar en `world.db`, que solo puede leer root.
- **Los respaldos hechos antes de activar el cifrado** siguen sin cifrar hasta que vencen.
- **world no respalda su propia base ni su `secret.key`:** se recomienda activar los snapshots automáticos del servidor.

## 11. Lista de verificación para el administrador

- [ ] 2FA activado y exigido a todos los usuarios del panel.
- [ ] Copia de la auditoría a un bucket activada, con regla de ciclo de vida en el bucket.
- [ ] Cifrado de respaldos activado y llave guardada fuera del servidor.
- [ ] Respaldos configurados en cada sitio, con el plazo que definió su propietario.
- [ ] Una restauración de prueba hecha.
- [ ] Snapshots automáticos del servidor activados.
- [ ] Revisión periódica de la auditoría y del historial de accesos.
