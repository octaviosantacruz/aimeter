# Extensión de navegador (opcional)

**No hace falta para usar AIMeter.** Los cuatro proveedores (Claude, Codex, OpenCode y Gemini) ya funcionan con sus fuentes locales.

Esta carpeta queda reservada para una futura extensión Manifest V3 (Chrome/Arc/Brave) que envíe límites web por `POST /api/v1/ingest` y se vincule con `POST /api/v1/pair/code` / `GET /pair`.

El daemon ya expone y documenta esos endpoints en [`../docs/api-contract.md`](../docs/api-contract.md).
