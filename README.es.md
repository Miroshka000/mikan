<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-en-dark.svg">
  <img alt="mikan: panel VPN sobre el núcleo Citrus" src=".github/assets/banner-en-light.svg" width="100%">
</picture>

<br>

**Un panel VPN que se cuida solo.**

[![Docs](https://img.shields.io/badge/docs-miroshka000.github.io%2Fmikan-f07a2e?style=flat-square)](https://miroshka000.github.io/mikan/en/)
[![Release](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=release&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![Image](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![License](https://img.shields.io/badge/license-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/core-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-channel-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-forum-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [فارسی](README.fa.md) · [Türkçe](README.tr.md) · **Español**

</div>

---

Instala mikan con un solo comando y él se encarga del resto: elige el camuflaje, esquiva los
bloqueos y le da a cada aplicación una configuración que de verdad puede usar. Tú te ocupas de
las personas, no de los archivos de configuración. El panel es gratuito y el código es abierto.

La documentación está en [inglés](https://miroshka000.github.io/mikan/en/) y en
[ruso](https://miroshka000.github.io/mikan/); el panel, en esos dos idiomas.

## Instalación

Necesitas un servidor con Ubuntu 22.04+ o Debian 12+ (amd64 o arm64) y al menos 400 MB de memoria.

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

El instalador pregunta el idioma del panel y, si tienes uno, un dominio. Instala Docker, busca
sitios de camuflaje REALITY cerca del servidor y al final muestra tu enlace de administración.
Después, `mikan` abre el menú de gestión.

- **Solo el panel**, cuando la VPN funciona en otros servidores: elige **Panel only** en el
  instalador o añade `--panel-only` (`… | sudo bash -s -- --panel-only`). Más tarde puedes
  poner un nodo en el servidor del panel con `mikan local-node add`.
- **Un nodo para un panel que ya funciona**: la página **Servers** del panel te da el comando.
  El instalador pide la clave del nodo por sí mismo, así que la clave no queda en el historial
  de la shell:

  ```bash
  curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
  ```

- **Sin preguntas**, para scripts: `… | sudo bash -s -- --yes --lang en --domain vpn.example.com --email you@example.com`
  (todas las opciones: `mikan install --help`).

Más en [Installation](https://miroshka000.github.io/mikan/en/start/install/).

## De qué se encarga mikan

<table>
<tr>
<td width="50%" valign="top">

### 🚀 Se instala sin ajustes a mano
El instalador pone Docker, obtiene un certificado HTTPS incluso sin dominio, encuentra sitios
de camuflaje cerca del servidor y levanta protocolos listos para usar. El panel de
administración solo se abre desde un enlace secreto, así que un extraño ni siquiera lo encuentra.
[Instalación →](https://miroshka000.github.io/mikan/en/start/install/)

</td>
<td width="50%" valign="top">

### 🛡️ Sobrevive a los bloqueos
Cuando usuarios de redes distintas dejan de llegar a un protocolo, el panel lo mueve a un puerto
libre o cambia su sitio de camuflaje por su cuenta. Las aplicaciones recogen el cambio en la
siguiente actualización de la suscripción.
[Correcciones automáticas →](https://miroshka000.github.io/mikan/en/protocols/autotune/)

</td>
</tr>
<tr>
<td valign="top">

### 🔄 Se actualiza sin miedo
Antes de cada actualización el panel hace una copia de seguridad y, si la nueva versión no
arranca, vuelve atrás. Si un nodo se cae o un certificado no se renueva, te escribe enseguida
por Telegram.
[Actualizaciones →](https://miroshka000.github.io/mikan/en/operations/updates/)

</td>
<td valign="top">

### 🤖 Los usuarios se arreglan sin ti
En el bot de Telegram y la Mini App los usuarios compran y renuevan su suscripción, ven sus
dispositivos y reciben avisos antes de que termine el plazo. Las pruebas gratuitas, los códigos
promocionales y los paquetes de tráfico funcionan ahí mismo.
[Telegram →](https://miroshka000.github.io/mikan/en/billing/telegram/)

</td>
</tr>
<tr>
<td valign="top">

### 🌐 Crece contigo
Un servidor nuevo se une con un comando y una clave del panel, y desde entonces se actualiza
desde el panel. El tráfico puede salir por otro servidor o por Cloudflare WARP.
[Nodos →](https://miroshka000.github.io/mikan/en/nodes/nodes/)

</td>
<td valign="top">

### 🧳 Mudanza sin enlaces nuevos
Los usuarios de Marzban, PasarGuard, Remnawave y 3x-ui llegan con su plazo y su tráfico. Apunta
el dominio antiguo a mikan y sus enlaces de suscripción de siempre siguen funcionando.
[Mudarse a mikan →](https://miroshka000.github.io/mikan/en/start/migrate/)

</td>
</tr>
</table>

## 🍋 Su propio núcleo: Citrus

La mayoría de los paneles se construyen alrededor de Xray. mikan tiene su propio núcleo,
[Citrus](https://github.com/getmikan/Citrus): nuestro fork de mihomo, que desarrollamos junto con
el panel. El nodo lo integra como biblioteca en lugar de ejecutarlo como un programa aparte. Por eso:

- el tráfico se cuenta dentro del núcleo, por usuario y por conexión, UDP incluido;
- la velocidad, el número de conexiones y las cuotas los limita el propio nodo, y ninguna
  configuración del cliente puede saltárselos;
- un usuario nuevo se conecta al instante, a uno eliminado se le cortan las conexiones al
  instante, y nadie más lo nota;
- las pruebas automáticas enfrentan los protocolos de Citrus a clientes reales de Xray y mihomo,
  así que la suscripción funciona tanto en Happ como en las aplicaciones Clash.

[Más sobre Citrus](https://miroshka000.github.io/mikan/en/start/citrus/) ·
[Sitio de Citrus](https://getmikan.github.io/Citrus/en/)

## Cada aplicación recibe lo que puede ejecutar

La suscripción reconoce la aplicación que la pide y le envía solo los protocolos que esa
aplicación puede arrancar. Tus usuarios nunca acaban con una clave que simplemente no funciona.
Cada protocolo sale de un preajuste, con sus claves ya generadas.

<!-- Mirrors "Who gets what" in site/src/content/docs/en/protocols/presets.mdx. -->

| Protocolo | Aplicaciones Clash | Happ, v2RayTun | Hiddify, Karing |
|---|:---:|:---:|:---:|
| VLESS · REALITY · Vision | ✅ | ✅ | ✅ |
| VLESS · REALITY · XHTTP | ✅ | ✅ | — |
| VLESS · REALITY · gRPC | ✅ | ✅ | ✅ |
| VLESS PQ | ✅ | ✅ | — |
| Trojan · REALITY | ✅ | ✅ | ✅ |
| VLESS · TLS · WebSocket | ✅ | ✅ | ✅ |
| CDN · VLESS · XHTTP | ✅ | ✅ | — |
| Hysteria2 | ✅ | ✅ | ✅ |
| TUIC v5 | ✅ | — | ✅ |
| AnyTLS | ✅ | — | ✅ ² |
| TrustTunnel | ✅ | — | — |
| ShadowQUIC | ✅ | — | — |
| Mieru | ✅ | — | — |
| Shadowsocks-2022 | ✅ | ✅ | ✅ |
| Sudoku ¹ | ✅ | — | — |
| Snell ¹ | ✅ | — | — |

<sub>¹ Una sola clave para todos los usuarios: sin contabilidad ni límites por usuario en estos. ² Hiddify recibe AnyTLS a partir de la versión 4.</sub>

Puertos, ajustes y detalles para cada aplicación:
[Protocol presets](https://miroshka000.github.io/mikan/en/protocols/presets/).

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
<img src=".github/assets/screens/en/phone-dashboard.webp" alt="Resumen en el teléfono" width="260">
</p>

## Cómo funciona

```mermaid
flowchart LR
    A[Navegador] -- HTTPS, enlace secreto --> P[panel mikan<br>usuarios · planes · suscripciones]
    P -- socket unix / TLS fijado --> N1[nodo mikan<br>con Citrus dentro]
    P -- TLS fijado --> N2[nodo remoto]
    C[Aplicaciones VPN] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. suscripción .-> P
```

El panel y el nodo son dos procesos de una misma imagen, así que actualizar o reiniciar el panel
no corta la VPN. Los nodos remotos se unen con una clave de la página **Servers**. En un servidor
en uso con clientes, el panel ocupa unos 14 MB de memoria, la base de datos unos 50 MB y el
núcleo unos 40 MB. Las suscripciones también pueden servirse desde otro servidor con
[mikan-sub](cmd/mikan-sub/README.md), y los bots, la facturación y la monitorización hablan con el
panel a través de su [API REST](https://miroshka000.github.io/mikan/en/api/).

## Gestión del servidor

`mikan` sin argumentos abre un menú en la terminal. Las mismas acciones existen como comandos:

| Comando | Qué hace |
|---|---|
| `mikan status` | contenedores, versiones, estado, actualización disponible |
| `mikan doctor` | revisa el servidor: Docker, puertos, cortafuegos, reloj, DNS, disco |
| `mikan logs [panel\|node]` | registros en vivo |
| `mikan update` | actualizar ahora: primero una copia de seguridad, vuelta atrás si falla |
| `mikan backup` · `restore FILE` | copias de seguridad en `/opt/mikan/backups` |
| `mikan url` · `reset-password` · `reset-path` · `disable-2fa` | recuperar el acceso al panel |

Todos los comandos: [The mikan command](https://miroshka000.github.io/mikan/en/operations/cli/).

## Actualizaciones

Una vez al día el panel busca una nueva versión y muestra qué ha cambiado. Pulsa **Update** o
activa la actualización automática en los ajustes. Cada versión está firmada, y un servidor solo
instala versiones firmadas.

Desde el 13 de diciembre de 2026 las versiones se firman con una segunda clave, en la que no
confían los servidores anteriores a 0.5.2.0. Esos servidores, 0.4.x incluidos, se actualizan a
mano una vez, como explica
[Updates](https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change).

## Acceso de soporte

Cuando necesitas ayuda, puedes dejar entrar al soporte oficial en tu panel durante 2, 6 o 24
horas, desde **Settings → Support**. Sin ese botón nadie entra, tampoco los desarrolladores de
mikan: el proyecto no tiene acceso permanente a tus servidores. Cada acción queda en el registro
de auditoría, y el acceso se cierra con un botón. `mikan support-access off` en el servidor lo
prohíbe del todo. Detalles: [Support access](https://miroshka000.github.io/mikan/en/operations/support-access/),
[soporte de pago](https://miroshka000.github.io/mikan/en/support/paid/).

## Compilar desde el código fuente

```bash
docker buildx build -t mikan:dev .            # imagen del panel y del nodo
cd web && pnpm install && pnpm dev            # interfaz de administración con recarga en caliente
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27, un PostgreSQL 18 de prueba y pg_dump
cd installer && cargo test                    # el instalador (Rust)
```

Los pull requests van a la rama `dev`. Las versiones salen de `main` y se publican desde etiquetas.

## ⛔ Forks y compilaciones de terceros

> [!CAUTION]
> **El mikan oficial solo está aquí:** el repositorio `Miroshka000/mikan`, la imagen
> `ghcr.io/miroshka000/mikan` y las versiones firmadas con la clave de mikan. Los complementos
> oficiales vienen solo del catálogo `getmikan/marketplace`. El registro de la comunidad
> `getmikan/marketplace-community` recoge complementos de terceros que mikan no revisa y de los
> que no se responsabiliza. Cualquier otra cosa no es mikan, se llame como se llame.
>
> El proyecto mikan considera potencialmente inseguro cualquier fork y cualquier compilación de
> otras fuentes:
>
> - **Las compilaciones oficiales se pueden comprobar.** Cada versión se compila automáticamente
>   a partir del código abierto de este repositorio y se firma, y el panel y el instalador solo
>   aceptan actualizaciones con esa firma. De qué está hecha la compilación de otra persona, solo
>   lo sabe su autor.
> - **Un fork no recibe nuestras actualizaciones.** No puede firmar versiones con la clave de
>   mikan, así que las correcciones de errores y vulnerabilidades solo le llegan si su autor las
>   traslada.
> - **No damos soporte a forks.** No los revisamos ni respondemos de los errores,
>   vulnerabilidades o pérdidas de datos que tengan. Las preguntas sobre compilaciones ajenas no
>   se atienden en el chat ni en los issues.
> - **El nombre no forma parte de la licencia.** La GPL v3 cubre el código, no el nombre mikan
>   ni su logotipo (sección 7 de la GPL v3, ver [NOTICE.md](NOTICE.md) y [TRADEMARK.md](TRADEMARK.md)).
>   Un fork debe usar otro nombre y no hacerse pasar por mikan.

## Licencia

mikan es software libre bajo la [GNU GPL v3](LICENSE) con los términos adicionales de
[NOTICE.md](NOTICE.md): conservar la atribución, no presentar una versión modificada como la
original, sin derechos sobre el nombre ni el logotipo. Copyright (C) 2026 Miroshka and Mikan.
Integra [Citrus](https://github.com/getmikan/Citrus), un fork de [mihomo](https://github.com/MetaCubeX/mihomo)
(GPL-3.0), y adapta partes de [3x-ui](https://github.com/MHSanaei/3x-ui) (GPL-3.0). Fuentes:
Unbounded, Onest, JetBrains Mono (SIL OFL 1.1).

<div align="center">
<sub>Hecho con 🍊</sub>
</div>
