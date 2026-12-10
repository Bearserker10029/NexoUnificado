# Protocolo de Collabora 26.04.6.2 capturado en vivo (2026-12-10)

Capturado desde el Nextcloud real del usuario (Chrome, usuario acme-admin) con un hook sobre
`WebSocket` del iframe de Collabora. Los tokens no se guardaron.

## 1. Token WOPI
POST {NC}/apps/richdocuments/token   (también bajo /index.php/)
  cabeceras: requesttoken (sesión web) u OCS-APIREQUEST: true + auth básica
  cuerpo JSON: {"fileId": 233}
  respuesta 200: {"urlSrc": "...", "token": "...", "token_ttl": ...}

## 2. WebSocket (URL compacta de 26.04)
wss://{host}/cool/ws?WOPISrc=<url WOPI>&access_token=<token>&access_token_ttl=<ttl>&no_auth_header=...&compat=/ws
Observadas 5 conexiones: 4 con la forma compacta (/cool/ws?...) y 1 con la forma antigua
`/cool/<WOPISrc codificado>/ws?WOPISrc=...&compat=...` (respaldo).

## 3. Mensajes cliente -> servidor (texto), en orden
  coolclient 0.1 <timestamp> <n>
  load url=<WOPISrc> lang=es-MX deviceFormFactor=desktop timezone=America/Bogota formattingMarks=false darkTheme=true darkBackground=true focusRingColor=#101010 accessibilityState=false clientvisiblearea=0
  useractive
  a11ystate false
  commandvalues command=.uno:StyleApply   (varias consultas de comandos)
  setviewreadonly value=false
  (luego) tileprocessed wids:..., clientvisiblearea x=.. y=.. width=.. height=..

Entrada de texto:
  mouse type=buttondown x=.. y=.. count=1 buttons=1 modifier=0 sequence=1
  mouse type=buttonup ...
  textinput id=0 text=H sequence=3        (un mensaje por carácter)
  key type=input char=32 key=0 sequence=7 (espacio)

Reemplazo global (PROBADO, funcionó: "prueba" -> "PRUEBA"):
  uno .uno:ExecuteSearch {"SearchItem.SearchString":{"type":"string","value":"prueba"},"SearchItem.ReplaceString":{"type":"string","value":"PRUEBA"},"SearchItem.Command":{"type":"long","value":3},"SearchItem.Backward":{"type":"boolean","value":false}}

## 4. Mensajes servidor -> cliente relevantes
  progress {id:find|connect|ready}, perm: edit, filemode:{readOnly:false,...}, wopi:{BaseFileName,...}
  status: {"mode":0,...,"type":"text"}      <- el documento está cargado
  loaded: viewid:4 views:1 isfirst:true     <- señal de carga completa
  viewinfo: [{"id":4,"userid":"acme-admin","username":"acme-admin",...}]
     => el nombre visible de la vista viene del UserFriendlyName que devuelve WOPI CheckFileInfo
        (Nextcloud lo toma del displayname de la cuenta: para la cuenta de servicio será "Asistente IA").
  invalidatecursor {viewId,...}, textselection, statechanged, invalidatetiles, jsdialog
  mensajes binarios (tiles PNG) ~117: se ignoran
  Autoguardado: "progress ... Exportando documento…" tras editar.

## 5. Notas
- El editor muestra un recorrido de bienvenida que absorbe el teclado hasta cerrarlo; se evita
  enviando antes `browsersetting action=update json={"WSDWelcomeVersion":"26.04.6.2","text.onboardingTourSeen":"true"}`
  (el cliente real lo envió al omitirlo).
- No se capturó el envío de `uno .uno:Save` ni la desconexión limpia: el autoguardado de Collabora se encarga.

## 6. Verificado después (2ª captura)
- WOPISrc = http://proxy:8082/index.php/apps/richdocuments/wopi/files/<fileId>_<instanceId>
  (base = wopi_callback_url de la config de richdocuments; instanceId y wopi_callback_url salen del
   HTML de GET /apps/richdocuments/index?fileId=N en los inputs initial-state-richdocuments-instanceId /
   -wopi_callback_url, valores en base64 de un JSON).
- El token endpoint devuelve urlSrc SIN WOPISrc (https://host/browser/<hash>/cool.html?), token (32 car.), token_ttl (número).
- Mensaje load: url=encodeURIComponent(WOPISrc) (sin token).
- WS: /cool/ws?WOPISrc=<WOPISrc>&access_token=..&access_token_ttl=..&no_auth_header=1&compat=
