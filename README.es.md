<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-en-dark.svg">
  <img alt="mikan: panel VPN sobre el núcleo Citrus" src=".github/assets/banner-en-light.svg" width="100%">
</picture>

<br>

**Un panel VPN rápido y bonito sobre el núcleo [Citrus](https://github.com/getmikan/Citrus): se instala con un solo comando y no hay que vigilarlo.**

[![Versión](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=versión&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![Imagen](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![Licencia](https://img.shields.io/badge/licencia-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/núcleo-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-canal-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-foro-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [فارسی](README.fa.md) · [Türkçe](README.tr.md) · **Español**

</div>

---

## Instalación

En un servidor nuevo con Ubuntu 22.04+ o Debian 12+ (amd64 o arm64):

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

El instalador pregunta el idioma del panel y un dominio opcional, comprueba que el dominio apunte al servidor, instala Docker si hace falta, elige sitios de camuflaje REALITY cerca de tu servidor e imprime tu enlace de administrador. Ejecuta `mikan` de nuevo en cualquier momento para abrir el menú de gestión.

Solo el panel, cuando la VPN funciona en otros servidores: elige **Panel only** en el instalador o añade `--panel-only` (`… | sudo bash -s -- --panel-only`). Más adelante, el servidor del panel puede recibir su propio nodo con `mikan local-node add`.

Para añadir un nodo a un panel existente: la página **Servidores** del panel (o `mikan node add`) te da el comando. El instalador pide la clave del nodo, así que la clave no queda en el historial de la shell:

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
```

Sin preguntas, para scripts: `… | sudo bash -s -- --yes --lang en --domain vpn.example.com --email you@example.com` (todos los parámetros: `mikan install --help`).

## Por qué mikan

<table>
<tr>
<td width="50%" valign="top">

### 🛡️ Sobrevive a los bloqueos por sí solo
mikan comprueba si los clientes reales siguen llegando a cada protocolo. Cuando un puerto se bloquea por el camino, mueve el protocolo a un puerto HTTPS libre; cuando un sitio de camuflaje REALITY deja de funcionar, elige uno nuevo cerca de tu servidor.

</td>
<td width="50%" valign="top">

### 📱 Cada app recibe lo que puede usar
Las suscripciones detectan la app (Happ, v2RayTun, Koala Clash, SlothClash, Clash Verge, FlClash, ClashFest, Hiddify, Shadowrocket y más) y le entregan solo los protocolos que realmente admite. Se acabó el «a mí no me funciona».

</td>
</tr>
<tr>
<td valign="top">

### 📊 Contabilidad exacta al byte
[Citrus](https://github.com/getmikan/Citrus), nuestro fork de mihomo, está integrado como biblioteca, así que el tráfico se cuenta por usuario en cada conexión, sin muestreo. Planes por tiempo y por gigabytes, días de facturación, límites de dispositivos y vinculación de dispositivos contra el uso compartido de claves.

</td>
<td valign="top">

### 🤖 Bot de Telegram y Mini App incluidos
Los suscriptores consultan su plan, sus dispositivos y las guías de conexión en un bot que configuras en el panel, abren la página de suscripción como Mini App de Telegram y reciben un aviso antes de que venza. También pueden comprar y renovar: Telegram Stars, tarjetas y SBP a través de YooKassa, o criptomonedas con CryptoBot. El panel entrega el enlace por sí mismo. Los envíos masivos respetan los límites de Telegram.

</td>
</tr>
<tr>
<td valign="top">

### 🪶 Ligero como una mandarina
Go y PostgreSQL, tres contenedores pequeños. En un servidor en funcionamiento con clientes: **~14 MB de RAM** para el panel, **~50 MB** para la base de datos, **~40 MB** para el núcleo VPN.

</td>
<td valign="top">

### 🔒 Blindado por defecto
Enlace de administrador secreto en un puerto aleatorio, HTTPS con Let's Encrypt (incluso para una IP sin dominio), argon2id, 2FA con TOTP, protección CSRF, CSP estricta, registro de auditoría. Los contenedores se ejecutan sin root, en solo lectura y sin ninguna capability.

</td>
</tr>
<tr>
<td valign="top">

### 🌐 WARP y cascadas de servidores
Cada nodo puede tener su propio WARP, registrado con un clic o a partir de tu configuración de WireGuard, y los protocolos pueden salir por otro nodo del panel (cliente → nodo A → nodo B → internet). Los protocolos, dominios y redes elegidos toman esas salidas; todo lo demás va directo.

</td>
<td valign="top">

### 🧩 API y claves para integraciones
Una API REST documentada en el propio panel, con claves de solo lectura o de acceso completo para bots, facturación y monitorización.

</td>
</tr>
</table>

## Códigos promocionales

Los administradores pueden crear códigos de descuento y códigos de días o tráfico de
bonificación. Los suscriptores aplican los códigos en la Mini App de Telegram, que además
muestra su historial de canjes. El tráfico de bonificación puede ir al saldo principal o a
un pool elegido. Las facturas con descuento solo están disponibles con métodos de pago que
admiten reembolsos: Telegram Stars y los adaptadores que declaran soporte de reembolsos.
Así, Mikan puede devolver un pago si la reserva del código vence antes de que el proveedor
lo confirme.

## Acceso de soporte

Si necesitas ayuda, tú mismo abres un acceso temporal: Ajustes → Soporte, por 2, 6 o 24 horas, con el nivel «ver», «cambiar» o «terminal». Sin ese botón nadie, ni siquiera los desarrolladores de mikan, entra en el panel: el proyecto no tiene acceso permanente a tus servidores y el panel no se conecta a ningún sitio por sí mismo. Cada acción del operador queda en el registro, el acceso se revoca con un botón y la terminal exige tu contraseña y 2FA y se graba. Para desactivar la función por completo, usa el interruptor de la misma tarjeta o ejecuta `mikan support-access off` en el servidor. Reglas del soporte de pago: [en el sitio](https://miroshka000.github.io/mikan/support/paid/).

## Capturas de pantalla

<table>
<tr>
<td width="50%"><img src=".github/assets/screens/en/dashboard.webp" alt="Resumen"></td>
<td width="50%"><img src=".github/assets/screens/en/users.webp" alt="Usuarios"></td>
</tr>
<tr>
<td><img src=".github/assets/screens/en/inbounds.webp" alt="Protocolos"></td>
<td><img src=".github/assets/screens/en/telegram.webp" alt="Bot de Telegram"></td>
</tr>
</table>

<p align="center">
<img src=".github/assets/screens/en/phone-subscription.webp" alt="Página de suscripción" width="260">
&nbsp;&nbsp;
<img src=".github/assets/screens/en/phone-dashboard.webp" alt="Resumen en un teléfono" width="260">
</p>

## Protocolos

Diecisiete protocolos, cada uno un preset con las claves generadas por ti. La suscripción da a cada app solo lo que ejecuta:

| Protocolo | Apps Clash<br><sub>núcleo mihomo</sub> | Apps Xray<br><sub>Happ, v2RayTun</sub> | Apps sing-box<br><sub>Hiddify, Karing</sub> |
|---|:---:|:---:|:---:|
| VLESS · REALITY · Vision | ✅ | ✅ | ✅ |
| VLESS · REALITY · XHTTP | ✅ | ✅ | — |
| VLESS · REALITY · gRPC | ✅ | ✅ | ✅ |
| VLESS PQ (cifrado poscuántico) | ✅ | ✅ | — |
| Trojan · REALITY | ✅ | ✅ | ✅ |
| VLESS · TLS · XHTTP | ✅ | ✅ | — |
| VLESS · TLS · Vision | ✅ | ✅ | ✅ |
| Hysteria2 | ✅ | ✅ | ✅ |
| TUIC v5 | ✅ | — | ✅ |
| AnyTLS | ✅ | — | ✅ |
| TrustTunnel | ✅ | — | — |
| ShadowQUIC | ✅ | — | — |
| Mieru | ✅ | — | — |
| Shadowsocks-2022 ¹ | ✅ | ✅ | ✅ |
| Sudoku ¹ | ✅ | — | — |
| Snell ¹ | ✅ | — | — |
| VMess (configuración propia) | ✅ | ✅ | ✅ |

<sub>¹ Una sola clave para todos los usuarios en mihomo: en estos protocolos no hay contabilidad ni límites por usuario. Los protocolos más nuevos se envían a las apps Clash solo cuando su núcleo es lo bastante reciente.</sub>

## Cómo funciona

```mermaid
flowchart LR
    A[Browser] -- HTTPS, secret link --> P[mikan panel<br>users · plans · subscriptions]
    P -- unix socket / pinned TLS --> N1[mikan node<br>Citrus inside]
    P -- pinned TLS --> N2[remote node]
    C[VPN apps] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. subscription .-> P
```

El panel y el nodo son dos procesos de una misma imagen. Actualiza o reinicia el panel y la VPN sigue funcionando. Añade nodos remotos con una clave de unión desde la página **Servidores**.

## Gestión del servidor

Ejecuta `mikan` para abrir el menú, o usa los comandos directamente:

| Comando | Qué hace |
|---|---|
| `mikan status` | contenedores, versiones, estado de salud, actualización disponible |
| `mikan logs [panel\|node]` | registros en vivo |
| `mikan url` | enlace de administrador |
| `mikan reset-password` · `reset-path` · `disable-2fa` | recuperar el acceso |
| `mikan update` | actualizar ahora (copia de seguridad antes, reversión automática) |
| `mikan backup` · `restore FILE` | copias de seguridad en `/opt/mikan/backups` |
| `mikan node …` · `mikan inbound …` | nodos y protocolos |
| `mikan local-node add` | en un panel instalado sin nodo propio: poner su nodo en este servidor |
| `mikan local-node remove` | en un panel con su nodo propio: quitar el nodo de este servidor, el panel sigue solo |
| `mikan targets scan` · `apply` | sitios de camuflaje REALITY cerca del servidor |
| `mikan join` | en un nodo: tomar una clave nueva del panel (pide la clave) |
| `mikan restart` | reiniciar los contenedores |
| `mikan doctor` | revisar el servidor: Docker, puertos, firewall, reloj, DNS, disco |
| `mikan support CÓDIGO` | enviar el diagnóstico a un ticket de soporte cuando el panel no responde |
| `mikan support-access on\|off` | permitir o prohibir el acceso de soporte en este servidor |
| `mikan api-lockdown [status\|off]` | en un nodo: el estado de la regla «API del nodo solo desde la IP del panel», o quitarla de inmediato |
| `mikan uninstall` | detener y quitar el comando, conservando los datos |

## Actualizaciones

El panel busca una versión nueva una vez al día y muestra qué ha cambiado. Activa la **actualización automática** en los ajustes, o pulsa **Actualizar**: el actualizador del host descarga la imagen de GitHub Packages, hace una copia de seguridad, migra la base de datos, reinicia y revierte si la versión nueva no arranca en buen estado. Cada manifiesto de versión está firmado.

Si estás en la 0.4.4 o anterior, actualiza primero a la 0.4.5; el paso a la 0.5 y a PostgreSQL llega después también con el botón Actualizar. Si te saltaste la 0.4.5, el comando de instalación de arriba actualiza un servidor existente.

Desde el 27 de diciembre de 2026 las versiones se firman con la segunda clave de firma de versiones, en la que los servidores anteriores a la 0.5.2.0 no confían: actualízalos antes de esa fecha, también los de la 0.4.x. Después, un servidor así se actualiza a mano, como explica la [página de actualizaciones](https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change).

## Compilar desde el código fuente

```bash
docker buildx build -t mikan:dev .            # panel + node image
cd web && pnpm install && pnpm dev            # admin UI with hot reload
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27, a test PostgreSQL 18 and pg_dump
cd installer && cargo test                    # the installer (Rust)
```

El desarrollo se hace en la rama `dev`; los pull requests hacia `main` se compilan y se prueban, y las versiones se publican a partir de etiquetas.

## ⛔ Forks y compilaciones de terceros

> [!CAUTION]
> **El mikan oficial está solo aquí:** el repositorio `Miroshka000/mikan`, la imagen `ghcr.io/miroshka000/mikan` y las versiones firmadas con la clave de mikan. Los complementos oficiales solo vienen del catálogo `getmikan/marketplace`; el registro comunitario `getmikan/marketplace-community` lista complementos de terceros que mikan no revisa ni respalda. Todo lo demás no es mikan, se llame como se llame.
>
> **El proyecto mikan considera potencialmente inseguro todo fork y toda compilación de otras fuentes.**
>
> **Las compilaciones oficiales se pueden comprobar.** Cada versión se compila automáticamente a partir del código abierto de este repositorio y se firma, y el panel y el instalador solo aceptan actualizaciones con esa firma. De qué está hecha una compilación ajena solo lo sabe su autor.
>
> **Un fork no recibe nuestras actualizaciones.** No puede firmar versiones con la clave de mikan, así que las correcciones de errores y vulnerabilidades no le llegan hasta que su autor las traslade, si es que lo hace.
>
> **No damos soporte a forks.** No los revisamos y no somos responsables de errores, vulnerabilidades ni pérdida de datos en ellos. Las preguntas sobre compilaciones ajenas no se atienden ni en el chat ni en los issues.
>
> **El nombre no forma parte de la licencia.** La GPL v3 cubre el código, no el nombre mikan ni su logotipo (sección 7 de la GPL v3, ver [NOTICE.md](NOTICE.md) y [TRADEMARK.md](TRADEMARK.md)). Un fork debe usar otro nombre y no hacerse pasar por mikan.

## Licencia

mikan es software libre bajo la [GNU GPL v3](LICENSE) con los términos adicionales de [NOTICE.md](NOTICE.md): conservar la atribución, no hacer pasar una versión modificada por la original, sin derechos sobre el nombre y el logotipo. Copyright (C) 2026 Miroshka and Mikan. Incluye [Citrus](https://github.com/getmikan/Citrus), fork de [mihomo](https://github.com/MetaCubeX/mihomo), (GPL-3.0) y adapta partes de [3x-ui](https://github.com/MHSanaei/3x-ui) (GPL-3.0). Fuentes: Unbounded, Onest, JetBrains Mono (SIL OFL 1.1).

<div align="center">
<sub>Hecho con 🍊</sub>
</div>
