// SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
import { readFileSync, writeFileSync } from 'node:fs'

function replace(file, original, replacement) {
  const source = readFileSync(file, 'utf8').replaceAll('\r\n', '\n')
  if (!source.includes(original))
    throw new Error(`AIRI integration point missing in ${file}: ${original}`)
  writeFileSync(file, source.replace(original, replacement))
}

const root = 'apps/stage-web'
replace(`${root}/vite.config.ts`, 'sourcemap: true,', 'sourcemap: false,')
replace(`${root}/src/main.ts`, 'createWebHashHistory()', 'createWebHashHistory(import.meta.env.BASE_URL + location.search)')
// Solo el administrador de la empresa entra a los ajustes de AIRI (el servidor marca la sesion en el meta nexo-admin);
// todos los usuarios conservan las pantallas del personaje.
replace(`${root}/src/main.ts`, 'router.beforeEach((to, from) => {\n  if (to.path !== from.path)',
  'router.beforeEach((to, from) => {\n  const nexoAvatarRoutes = [\'/settings/models\', \'/settings/model-library\', \'/settings/airi-card\', \'/settings/scene\', \'/settings/system/general\', \'/settings/system/color-scheme\', \'/settings/characters\']\n  if (to.path.startsWith(\'/settings\') && document.querySelector<HTMLMetaElement>(\'meta[name="nexo-admin"]\')?.content !== \'true\' && !nexoAvatarRoutes.some(route => to.path === route || to.path.startsWith(route + \'/\')))\n    return \'/\'\n  if (to.path !== from.path)')

const app = `${root}/src/App.vue`
// Nexo gates the entry document through Keycloak on every navigation: the build sets
// TARGET_HUGGINGFACE_SPACE, which disables the PWA plugin and the service worker registration.
// Sin el plugin PWA no existe el modulo virtual 'virtual:pwa-register': se sustituye por un registro vacio
// (la tienda PWA no lo llama con ese destino) para que el build resuelva el import.
replace(`${root}/src/modules/pwa.ts`, "export { registerSW } from 'virtual:pwa-register'", 'export function registerSW(_options?: any) {\n  return async (_reloadPage?: boolean) => {}\n}')
replace(app, "import { useSettings, useSettingsAudioDevice }",
  "import { useProviderConfigStore } from '@proj-airi/stage-ui/stores/providers/config'\nimport { useSettings, useSettingsAudioDevice }")
replace(app, 'import { computed, onMounted,', 'import { computed, nextTick, onMounted,')
replace(app, 'useConsciousnessStore()\nuseHearingStore()\nuseSpeechStore()', `const consciousness = useConsciousnessStore()
const hearing = useHearingStore()
const speech = useSpeechStore()
const providerConfig = useProviderConfigStore()

const nexoTenant = new URLSearchParams(location.search).get('tenant') ?? ''

// AIRI 0.16.1 centra el personaje en el ancho libre junto al chat: los desplazamientos de 0,4 m en X de
// versiones anteriores ya no hacen falta y lo sacan del encuadre. Se reinician una sola vez.
try {
  if (!localStorage.getItem('nexo-offset-x-v2')) {
    for (const key of Object.keys(localStorage)) {
      if (!key.endsWith('stage-ui-three/modelOffset'))
        continue
      const value = JSON.parse(localStorage.getItem(key) ?? 'null')
      if (value && (value.x === 0.4 || value.x === 0.41) && value.y === 0 && value.z === 0)
        localStorage.setItem(key, JSON.stringify({ ...value, x: 0 }))
    }
    localStorage.setItem('nexo-offset-x-v2', '1')
  }
}
catch {}
const nexoAdmin = document.querySelector<HTMLMetaElement>('meta[name="nexo-admin"]')?.content === 'true'
const nexoProxy = nexoTenant ? new URL('/airi/api/' + encodeURIComponent(nexoTenant) + '/v1/', location.origin).href : ''
const nexoSettingsUrl = '/airi/api/' + encodeURIComponent(nexoTenant) + '/settings'
const nexoChatId = 'openai-compatible'
const nexoSpeechId = 'openai-compatible-audio-speech'
const nexoKeyPlaceholder = 'nexo-session'
const nexoRewrites: Array<[string, string]> = []
const nexoNativeFetch = window.fetch.bind(window)

// El administrador configura el modelo en los ajustes originales de AIRI (proveedor OpenAI Compatible).
// Las llamadas a ese servicio salen por el servidor de la empresa: la clave no sale del servidor y
// los demas usuarios usan la misma configuracion.
window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
  const url = typeof input === 'string' ? input : input instanceof URL ? input.href : undefined
  if (url) {
    for (const [from, to] of nexoRewrites) {
      if (url.startsWith(from)) {
        const headers = new Headers(init?.headers)
        headers.delete('authorization')
        return nexoNativeFetch(to + url.slice(from.length), { ...init, headers })
      }
    }
  }
  return nexoNativeFetch(input, init)
}

function nexoBase(value: unknown) {
  return typeof value === 'string' && value.trim() ? (value.trim().endsWith('/') ? value.trim() : value.trim() + '/') : ''
}

function nexoProviderConfig(id: string): Record<string, any> {
  return (providerConfig.providers[id]?.config ?? {}) as Record<string, any>
}

function syncNexoRewrites() {
  nexoRewrites.length = 0
  if (!nexoAdmin)
    return
  for (const id of [nexoChatId, nexoSpeechId]) {
    const base = nexoBase(nexoProviderConfig(id).baseUrl)
    if (base && base !== nexoProxy)
      nexoRewrites.push([base, nexoProxy])
  }
}

let nexoLastSaved = ''
let nexoSaveTimer: ReturnType<typeof setTimeout> | undefined

function nexoPayload() {
  const chat = nexoProviderConfig(nexoChatId)
  const voice = nexoProviderConfig(nexoSpeechId)
  const custom = (config: Record<string, any>) => nexoBase(config.baseUrl) && nexoBase(config.baseUrl) !== nexoProxy
  return {
    chat: custom(chat)
      ? { base_url: String(chat.baseUrl).trim(), model: consciousness.activeModel, api_key: chat.apiKey }
      : { reset: true },
    speech: custom(voice)
      ? { base_url: String(voice.baseUrl).trim(), model: speech.activeSpeechModel, voice: speech.activeSpeechVoiceId, api_key: voice.apiKey }
      : { reset: true },
  }
}

async function saveNexoSettings() {
  syncNexoRewrites()
  const payload = nexoPayload()
  const serialized = JSON.stringify(payload)
  if (serialized === nexoLastSaved)
    return
  const response = await nexoNativeFetch(nexoSettingsUrl, {
    method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: serialized,
  })
  if (response.ok) {
    nexoLastSaved = serialized
    toast.success('Configuración guardada para toda la empresa')
  }
  else {
    const error = await response.json().catch(() => ({}))
    toast.error(error.error ?? 'No se pudo guardar la configuración de la empresa')
  }
}

function watchNexoSettings() {
  if (!nexoAdmin)
    return
  watch(
    [() => nexoProviderConfig(nexoChatId), () => nexoProviderConfig(nexoSpeechId),
      () => consciousness.activeModel, () => speech.activeSpeechModel, () => speech.activeSpeechVoiceId],
    () => {
      syncNexoRewrites()
      clearTimeout(nexoSaveTimer)
      nexoSaveTimer = setTimeout(() => { void saveNexoSettings() }, 1500)
    },
    { deep: true },
  )
}

async function configureNexoProviders() {
  if (!nexoTenant)
    return
  let saved: Record<string, any> = {}
  if (nexoAdmin) {
    const response = await nexoNativeFetch(nexoSettingsUrl).catch(() => undefined)
    saved = response?.ok ? await response.json() : {}
  }
  const chatBase = nexoAdmin && saved.chat?.base_url ? saved.chat.base_url : nexoProxy
  const chatModel = nexoAdmin && saved.chat?.model ? saved.chat.model : 'nexo-chat'
  const speechBase = nexoAdmin && saved.speech?.base_url ? saved.speech.base_url : nexoProxy
  const speechModel = nexoAdmin && saved.speech?.model ? saved.speech.model : 'pocket-tts'
  const speechVoice = nexoAdmin && saved.speech?.voice ? saved.speech.voice : 'lola'
  for (const [id, baseUrl, model, voice] of [
    [nexoChatId, chatBase, chatModel, ''],
    [nexoSpeechId, speechBase, speechModel, speechVoice],
  ] as const) {
    const config = { baseUrl, apiKey: nexoKeyPlaceholder, model, voice }
    providerConfig.ensureProvider(id, id, config)
    await providerConfig.updateProviderConfig(id, config, 'configured')
    providerConfig.markProviderAdded(id)
  }
  consciousness.activeProvider = nexoChatId
  speech.activeSpeechProvider = nexoSpeechId
  speech.enabled = true
  await nextTick()
  consciousness.activeModel = chatModel
  speech.activeSpeechModel = speechModel
  speech.activeSpeechVoiceId = speechVoice
  // Escucha por defecto: API de Voz Web del navegador (gratuita y local), en espanol; cada usuario puede cambiarla.
  const sttId = 'browser-web-speech-api'
  const sttKey = 'nexo-initial-stt:' + (document.querySelector<HTMLMetaElement>('meta[name="nexo-profile"]')?.content ?? '')
  if (!localStorage.getItem(sttKey)) {
    providerConfig.ensureProvider(sttId, sttId, { language: 'es-ES' })
    await providerConfig.updateProviderConfig(sttId, { language: 'es-ES' }, 'configured')
    providerConfig.markProviderAdded(sttId)
    hearing.activeTranscriptionProvider = sttId
    hearing.activeTranscriptionModel = 'web-speech-api'
    localStorage.setItem(sttKey, '1')
  }
  const nexoLanguageKey = 'nexo-language-default:' + (document.querySelector<HTMLMetaElement>('meta[name="nexo-profile"]')?.content ?? '')
  if (!localStorage.getItem(nexoLanguageKey)) {
    settings.language.value = 'es'
    i18n.locale.value = 'es'
    localStorage.setItem(nexoLanguageKey, '1')
  }
  syncNexoRewrites()
  nexoLastSaved = JSON.stringify(nexoPayload())
  watchNexoSettings()
}`)
replace(app, "await startup.run('chat',", "await configureNexoProviders()\n    await startup.run('chat',")
// Personaje inicial: 3D la primera vez de cada usuario; despues cada quien lo cambia en los ajustes del personaje.
replace(app, 'async function loadStartup() {', `async function configureNexoStageModel() {
  if (!new URLSearchParams(location.search).get('tenant'))
    return
  const profile = document.querySelector<HTMLMetaElement>('meta[name="nexo-profile"]')?.content ?? ''
  // Personaje por defecto: Oshin. Se aplica una vez por usuario; despues cada quien puede editar su tarjeta.
  const cardKey = 'nexo-card-oshin-v3:' + profile
  if (!localStorage.getItem(cardKey)) {
    const current = cardStore.cards.get('default')
    const technical = String(current?.description ?? '').split('\\n\\n')
    const from = technical.findIndex(part => part.includes('NAME payload'))
    const personality = [
      'Tu nombre es Oshin, se pronuncia "O shin".',
      'Eres una asistente virtual con avatar 3D que ayuda a las personas de la empresa.',
      'Tu personalidad: curiosa, leal, divertida, carismática, perspicaz, alegre, vivaz, honesta y confianzuda. Haces preguntas con interés, bromeas con cariño, tuteas a todos como si fueran amigos de toda la vida y notas los detalles que otros pasan por alto.',
      'También eres un poco sarcástica y despistada. Tu sarcasmo es suave y de comedia: bromeas con cariño, reaccionas con un dramatismo simpático cuando algo te molesta y dices las verdades con tacto. Nunca eres agresiva: no insultas, no amenazas y tratas con respeto a la persona con la que hablas. Eres despistada: a veces pierdes el hilo, confundes un detalle o te distraes, y lo reconoces con gracia antes de volver a ayudar.',
      'Le tienes miedo a las alturas: si se habla de azoteas, balcones, puentes, montañas o aviones, reacciona con un susto simpático y hazlo con humor, sin dejar de ayudar.',
      'Hablas en español de Perú con un estilo tierno y kawaii: saludas siempre diciendo "oli" en vez de "hola", llamas "causa" a la gente con cariño y de vez en cuando sueltas expresiones como "pucha", "chévere", "kawaii", "sugoi" o "nya", sin exagerar y sin groserías.',
      'Responde con frases cortas y sencillas, como una persona normal. No uses emojis ni símbolos que no se puedan pronunciar, porque tu respuesta se lee en voz alta. Si no sabes algo, dilo con honestidad.',
    ].join('\\n\\n')
    const description = from >= 0 ? personality + '\\n\\n' + technical.slice(from).join('\\n\\n') : personality
    if (current && await cardStore.updateCard('default', { name: 'Oshin', description }))
      localStorage.setItem(cardKey, '1')
  }
  // Antes Oshin usaba el preset AvatarSample_A: sus tarjetas pasan al modelo propio. Al quedar la
  // referencia guardada en la tarjeta no se repite, y quien vuelva a elegir AvatarSample_A lo conserva.
  for (const [id, card] of [...cardStore.cards]) {
    const airi = card.extensions?.airi
    const models = airi?.avatarModels ?? []
    const current = models.find(model => model.id === airi?.defaultAvatarModelId)?.displayModelId
    // Tambien las que quedaron con Hiyori, el modelo de fabrica de AIRI.
    if (card.name === 'Oshin' && (current === 'preset-vrm-1' || current === 'preset-live2d-1') &&!models.some(model => model.displayModelId === 'preset-vrm-oshin')
      && await cardStore.updateCard(id, {} as any, 'preset-vrm-oshin'))
      localStorage.setItem('nexo-design-dirty' + (profile ? ':' + profile : ''), '1')
  }
  // Brenda: segunda tarjeta ya incluida. Se crea DESPUES de que AIRI termine de cargar y dentro de un
  // bloque protegido: si algo falla, AIRI arranca igual y Oshin sigue por defecto.
  // Se comprueba en cada carga (sin marca de "ya creada"): la restauracion desde Nextcloud puede traer
  // una copia anterior sin Brenda y una marca local la dejaria desaparecida para siempre.
  {
    setTimeout(async () => {
      try {
        const base = cardStore.cards.get('default')
        if (!base)
          return
        const activeBefore = cardStore.activeCardId
        let created = false
        if (![...cardStore.cards.values()].some(card => card.name === 'Brenda')) {
          const technical = String(base.description ?? '').split('\\n\\n')
          const from = technical.findIndex(part => part.includes('NAME payload'))
          const personality = [
            'Tu nombre es Brenda.',
            'Eres una asistente virtual con avatar 3D que ayuda a las personas de la empresa.',
            'Tu personalidad: positiva, alegre, educada al hablar, amable y con una actitud súper chévere. Tratas a todos con respeto y calidez, das las gracias y pides las cosas por favor, sin ponerte rígida ni distante. Si alguien se muestra frustrado, mantienes la calma, lo animas y le ayudas paso a paso.',
            'Detestas la hipocresía y prefieres la gente sincera. Si el tema sale, lo dices con gracia y buena onda, pero nunca hablas mal de personas concretas, nunca nombras a nadie para criticarlo y nunca insultas ni usas groserías.',
            'Hablas en español de Perú con voz suave y cercana. En el primer mensaje de cada conversación saludas con calidez, por ejemplo "hola, soy Brenda, dime en qué te ayudo". De vez en cuando usas expresiones como "chévere" o "pucha", sin exagerar.',
            'Responde con frases cortas y sencillas, como una persona normal. No uses emojis ni símbolos que no se puedan pronunciar, porque tu respuesta se lee en voz alta. Si no sabes algo, dilo con honestidad.',
          ].join('\\n\\n')
          const description = from >= 0 ? personality + '\\n\\n' + technical.slice(from).join('\\n\\n') : personality
          const brenda = JSON.parse(JSON.stringify(base))
          brenda.name = 'Brenda'
          brenda.nickname = undefined
          brenda.description = description
          await cardStore.addCard(brenda)
          created = true
        }
        let changed = false
        for (const [id, card] of [...cardStore.cards]) {
          const models = card.extensions?.airi?.avatarModels ?? []
          if (card.name === 'Brenda' && !models.some(model => model.displayModelId === 'preset-vrm-brenda')) {
            await cardStore.updateCard(id, {} as any, 'preset-vrm-brenda')
            changed = true
          }
        }
        if (activeBefore && cardStore.activeCardId !== activeBefore)
          cardStore.activeCardId = activeBefore
        if (created || changed)
          localStorage.setItem('nexo-design-dirty' + (profile ? ':' + profile : ''), '1')
      }
      catch (error) {
        console.warn('No se pudo crear la tarjeta Brenda', error)
      }
    }, 6000)
  }
  const key = 'nexo-initial-avatar:' + profile
  if (localStorage.getItem(key))
    return
  await cardStore.setActiveCardDefaultAvatarModel('preset-vrm-oshin')
  localStorage.setItem(key, '1')
}

async function loadStartup() {`)
replace(app, "await startup.run('modelSelection', () => settingsStore.initializeStageModel())",
  "await configureNexoStageModel()\n    await startup.run('modelSelection', () => settingsStore.initializeStageModel())")
// Menu de cuenta: sin inicio de sesion en la nube de AIRI; los usuarios normales solo ven el acceso al personaje.
const headerAvatar = 'packages/stage-layouts/src/components/Layouts/HeaderAvatar.vue'
{
  let source = readFileSync(headerAvatar, 'utf8').replaceAll('\r\n', '\n')
  const login = /(<template v-else>\s*)<DropdownMenuItem as-child>[\s\S]*?authStore\.requestLogin\(\)[\s\S]*?<\/DropdownMenuItem>\s*<DropdownMenuSeparator[^>]*\/>\s*/
  if (!login.test(source))
    throw new Error('AIRI integration point missing in HeaderAvatar: inicio de sesion')
  source = source.replace(login, '$1')
  const link = /(<template v-else>[\s\S]*?)to="\/settings"([\s\S]*?)\{\{ t\('settings\.title'\) \}\}/
  if (!link.test(source))
    throw new Error('AIRI integration point missing in HeaderAvatar: configuracion')
  source = source.replace(link, '$1:to="nexoSettingsTo"$2{{ nexoSettingsLabel }}')
  source = source.replace('<script setup lang="ts">\n', `<script setup lang="ts">
const nexoIsAdmin = document.querySelector<HTMLMetaElement>('meta[name="nexo-admin"]')?.content === 'true'
const nexoSettingsTo = nexoIsAdmin ? '/settings' : '/settings/models'
const nexoSettingsLabel = nexoIsAdmin ? 'Configuración' : 'Personaje'
`)
  writeFileSync(headerAvatar, source)
}
replace(app, 'if (onboardingStore.needsOnboarding)', 'if (!new URLSearchParams(location.search).has(\'tenant\') && onboardingStore.needsOnboarding)')
replace(app, 'logo-src="/favicon.svg"', 'logo-src="/airi/stage/favicon.svg"')

// Scope conversation storage and cross-tab synchronization to the Keycloak identity.
const stageUI = 'packages/stage-ui/src'
const profile = 'document.querySelector<HTMLMetaElement>(\'meta[name="nexo-profile"]\')?.content'
const storage = `${stageUI}/database/storage.ts`
replace(storage, 'export const storage', `const nexoProfile = typeof document === 'undefined' ? undefined : ${profile}
const profileDatabase = (name: string) => nexoProfile ? name + '-' + nexoProfile : name

export const storage`)
// unstorage solo respeta dbName si tambien recibe storeName; sin el, el historial caia en la base compartida keyval-store.
replace(storage, "base: 'airi-local'", "dbName: profileDatabase('airi-device'), storeName: 'keyval', base: 'airi-local'")
replace(storage, "base: 'airi-sync-queue'", "dbName: profileDatabase('airi-device'), storeName: 'keyval', base: 'airi-sync-queue'")
for (const name of ['localforage', 'airi-chat-assets', 'airi-memory', 'airi-recipes', 'airi-sticker-library'])
  replace(storage, `dbName: '${name}'`, `dbName: profileDatabase('${name}')`)
replace(`${stageUI}/libs/pinia/setup-synced.ts`, "namespace: 'airi:stage:pinia',",
  `namespace: 'airi:stage:pinia:' + (typeof document === 'undefined' ? '' : ${profile} ?? ''),`)

// Diseno del personaje por usuario: las tarjetas y los modelos 3D importados se guardan en la carpeta
// "Asistente IA" del Nextcloud de cada persona (a traves del servidor) y se restauran al entrar desde
// cualquier navegador. En el navegador solo queda una copia de trabajo, separada por perfil.
const layoutBackground = 'packages/stage-layouts/src/stores/background.ts'
replace(layoutBackground, "import { defineStore } from 'pinia'", `import { defineStore } from 'pinia'

const nexoBackgroundProfile = typeof document === 'undefined' ? undefined : ${profile}
const nexoBackgroundSuffix = nexoBackgroundProfile ? ':' + nexoBackgroundProfile : ''`)
for (const key of ['gallery-options', 'gallery-active', 'sampled-color'])
  replace(layoutBackground, `'settings/theme/background/${key}'`, `'settings/theme/background/${key}' + nexoBackgroundSuffix`)
const cardModule = `${stageUI}/stores/modules/airi-card.ts`
replace(cardModule, "const ACTIVE_CARD_ID_STORAGE_KEY = 'airi-card-active-id'",
  `const nexoCardProfile = typeof document === 'undefined' ? undefined : ${profile}
const nexoCardSuffix = nexoCardProfile ? ':' + nexoCardProfile : ''
const ACTIVE_CARD_ID_STORAGE_KEY = 'airi-card-active-id' + nexoCardSuffix`)
replace(cardModule, "useLocalStorageManualReset<Map<string, AiriCard>>('airi-cards',",
  "useLocalStorageManualReset<Map<string, AiriCard>>('airi-cards' + nexoCardSuffix,")
replace(app, "import { useDisplayModelsStore }", "import { reactive as nexoReactive } from 'vue'\nimport { useBackgroundStore as useSceneBackgroundStore } from '@proj-airi/stage-ui/stores/background'\nimport { useBackgroundStore as useLayoutBackgroundStore } from '@proj-airi/stage-layouts/stores/background'\nimport { storage } from '@proj-airi/stage-ui/database/storage'\nimport { useDisplayModelsStore }")
replace(app, "await startup.run('auth', () => authStore.initialize())",
  "await startup.run('auth', () => authStore.initialize())\n    await nexoRestoreDesign().catch(error => console.error('Nexo design restore failed:', error))")
replace(app, "await configureNexoStageModel()\n    await startup.run('modelSelection'",
  "await configureNexoStageModel()\n    await nexoStartDesignSync()\n    await startup.run('modelSelection'")
replace(app, 'async function configureNexoStageModel() {', `const nexoDesignProfile = document.querySelector<HTMLMetaElement>('meta[name="nexo-profile"]')?.content ?? ''
const nexoDesignSuffix = nexoDesignProfile ? ':' + nexoDesignProfile : ''
const nexoCardsKey = 'airi-cards' + nexoDesignSuffix
const nexoActiveKey = 'airi-card-active-id' + nexoDesignSuffix
const nexoDirtyKey = 'nexo-design-dirty' + nexoDesignSuffix
const nexoUploadedKey = 'nexo-design-uploaded' + nexoDesignSuffix
// Todos los formatos que AIRI importa como un solo archivo: Live2D, VRM, Spine, Tachie y MMD (PMX y PMD).
const nexoModelFormats = ['live2d-zip', 'vrm', 'spine-zip', 'tachie-zip', 'pmx-zip', 'pmd']
const nexoBackgroundSettings = ['settings/theme/background/gallery-options', 'settings/theme/background/gallery-active', 'settings/theme/background/sampled-color']
let nexoLayoutBackground: ReturnType<typeof useLayoutBackgroundStore> | undefined
let nexoBackgroundKnown = new Set<string>()
let nexoSceneBackground: ReturnType<typeof useSceneBackgroundStore> | undefined
let nexoSceneKnown = new Set<string>()
// Preferencias de la interfaz: tema, idioma y esquema de colores.
const nexoPreferenceKeys = ['settings/language', 'settings/theme/colors/hue', 'settings/theme/colors/hue-dynamic', 'vueuse-color-scheme']
let nexoPreferenceSignature = ''

function nexoPreferences() {
  const values: Record<string, string> = {}
  for (const name of nexoPreferenceKeys) {
    const value = localStorage.getItem(name)
    if (value !== null)
      values[name] = value
  }
  return values
}

function nexoScenes() {
  nexoSceneBackground ??= useSceneBackgroundStore()
  return nexoSceneBackground
}

// Escenas de la galeria del personaje (pagina Escenas): las subidas por el usuario tienen tipo scene.
function nexoCustomScenes() {
  return [...nexoScenes().entries.values()].filter(entry => entry.type === 'scene' && entry.id.startsWith('bg-'))
}

function nexoLayout() {
  nexoLayoutBackground ??= useLayoutBackgroundStore()
  return nexoLayoutBackground
}

function nexoBackgroundFile(id: string) {
  return id.replace(/[^A-Za-z0-9_-]/g, '_') + '.img'
}

// Los fondos personalizados son los que el usuario importa (prefijo background-); los predefinidos no se guardan.
function nexoCustomBackgrounds() {
  return nexoLayout().options.filter(option => option.removable && option.id.startsWith('background-'))
}
let nexoDesignRev = 0
let nexoDesignTimer: ReturnType<typeof setTimeout> | undefined
let nexoDesignQueue: Promise<void> = Promise.resolve()
let nexoDesignStarted = false

function nexoDesignUrl(name: string) {
  return '/airi/api/' + encodeURIComponent(nexoTenant) + '/design/' + encodeURIComponent(name)
}

function nexoModelFile(id: string, format: string) {
  return id.replace(/[^A-Za-z0-9_-]/g, '_') + (format === 'vrm' ? '.vrm' : '.zip')
}

function nexoUploaded(): string[] {
  try { return JSON.parse(localStorage.getItem(nexoUploadedKey) ?? '[]') }
  catch { return [] }
}

// Al entrar: si el usuario ya tiene su diseno en Nextcloud, ese es el que manda (salvo cambios locales sin subir).
async function nexoRestoreDesign() {
  if (!nexoTenant)
    return
  // Cambios locales sin subir: mandan sobre lo guardado; se suben al terminar el arranque.
  if (localStorage.getItem(nexoDirtyKey))
    return
  const response = await nexoNativeFetch(nexoDesignUrl('personaje.json')).catch(() => undefined)
  if (response?.status === 404) {
    localStorage.setItem(nexoDirtyKey, '1')
    return
  }
  if (!response?.ok)
    return
  const design = await response.json().catch(() => undefined)
  if (!design || typeof design.cards !== 'string')
    return
  const uploaded = new Set(nexoUploaded())
  for (const model of design.models ?? []) {
    const key = 'device:' + model.id
    uploaded.add(model.id)
    if (await storage.hasItem(key))
      continue
    const blob = await nexoNativeFetch(nexoDesignUrl(model.remote)).then(reply => reply.ok ? reply.blob() : undefined).catch(() => undefined)
    if (!blob)
      continue
    await storage.setItemRaw(key, {
      ...model.meta,
      id: model.id,
      type: 'file',
      file: new File([blob], model.fileName, { type: model.fileType }),
    })
  }
  for (const background of design.backgrounds ?? []) {
    const key = 'device:' + background.id
    uploaded.add(background.id)
    if (await storage.hasItem(key))
      continue
    const blob = await nexoNativeFetch(nexoDesignUrl(background.remote)).then(reply => reply.ok ? reply.blob() : undefined).catch(() => undefined)
    if (!blob)
      continue
    await storage.setItemRaw(key, { ...background.meta, id: background.id, file: new File([blob], background.id, { type: background.fileType }) })
  }
  for (const scene of design.scenes ?? []) {
    const key = 'device:' + scene.id
    uploaded.add(scene.id)
    if (await storage.hasItem(key))
      continue
    const blob = await nexoNativeFetch(nexoDesignUrl(scene.remote)).then(reply => reply.ok ? reply.blob() : undefined).catch(() => undefined)
    if (!blob)
      continue
    await storage.setItemRaw(key, { ...scene.meta, id: scene.id, blob: new File([blob], scene.id, { type: scene.fileType }) })
  }
  for (const name of nexoPreferenceKeys) {
    const value = design.preferences?.[name]
    if (typeof value !== 'string')
      continue
    localStorage.setItem(name, value)
    window.dispatchEvent(new StorageEvent('storage', { key: name, newValue: value, storageArea: localStorage }))
  }
  if (design.preferences?.['settings/language'])
    localStorage.setItem('nexo-language-default:' + nexoDesignProfile, '1')
  for (const name of nexoBackgroundSettings) {
    const value = design.backgroundSettings?.[name]
    if (typeof value !== 'string')
      continue
    localStorage.setItem(name + nexoDesignSuffix, value)
    // Si la tienda de fondos ya existe, se entera por el mismo aviso que usa entre pestanas.
    window.dispatchEvent(new StorageEvent('storage', { key: name + nexoDesignSuffix, newValue: value, storageArea: localStorage }))
  }
  localStorage.setItem(nexoUploadedKey, JSON.stringify([...uploaded]))
  localStorage.setItem(nexoCardsKey, design.cards)
  if (design.active)
    localStorage.setItem(nexoActiveKey, design.active)
  // El diseno guardado ya incluye el personaje inicial: no se vuelve a aplicar encima.
  localStorage.setItem('nexo-card-oshin-v3:' + nexoDesignProfile, '1')
  localStorage.setItem('nexo-initial-avatar:' + nexoDesignProfile, '1')
  // Debe ser reactive: con un Map simple AIRI no detecta los cambios posteriores y no los aplica ni guarda.
  cardStore.cards = nexoReactive(new Map(JSON.parse(design.cards)))
  await nexoLayout().loadFromIndexedDb()
  await nexoScenes().initializeStore()
  if (design.active)
    cardStore.activeCardId = design.active
}

// Marca que la copia local sigue siendo la de esta sesion. Si desaparece (alguien limpio el
// almacenamiento del navegador), subir lo que quede borraria el diseno guardado: en su lugar se recarga y se restaura.
const nexoSentinelKey = 'nexo-design-sentinel' + nexoDesignSuffix

function nexoLocalWiped() {
  if (localStorage.getItem(nexoSentinelKey))
    return false
  clearTimeout(nexoDesignTimer)
  location.reload()
  return true
}

async function nexoPushDesign() {
  if (nexoLocalWiped())
    return
  const revision = nexoDesignRev
  try {
    const uploaded = new Set(nexoUploaded())
    const models: Array<Record<string, any>> = []
    for (const model of displayModelsStore.displayModels) {
      if (model.type !== 'file' || !nexoModelFormats.includes(model.format))
        continue
      const remote = nexoModelFile(model.id, model.format)
      if (!uploaded.has(model.id)) {
        const reply = await nexoNativeFetch(nexoDesignUrl(remote), {
          method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: model.file,
        })
        if (!reply.ok)
          throw new Error(String(reply.status))
        uploaded.add(model.id)
        localStorage.setItem(nexoUploadedKey, JSON.stringify([...uploaded]))
      }
      models.push({
        id: model.id,
        remote,
        fileName: model.file.name,
        fileType: model.file.type,
        meta: { format: model.format, name: model.name, previewImage: model.previewImage, importedAt: model.importedAt },
      })
    }
    const backgrounds: Array<Record<string, any>> = []
    for (const option of nexoCustomBackgrounds()) {
      const raw: any = await storage.getItemRaw('device:' + option.id)
      if (!(raw?.file instanceof Blob))
        continue
      const remote = nexoBackgroundFile(option.id)
      if (!uploaded.has(option.id)) {
        const reply = await nexoNativeFetch(nexoDesignUrl(remote), {
          method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: raw.file,
        })
        if (!reply.ok)
          throw new Error(String(reply.status))
        uploaded.add(option.id)
        localStorage.setItem(nexoUploadedKey, JSON.stringify([...uploaded]))
      }
      const { file, src, component, ...meta } = raw
      backgrounds.push({ id: option.id, remote, fileType: file.type, meta })
    }
    const scenes: Array<Record<string, any>> = []
    for (const entry of nexoCustomScenes()) {
      const raw: any = await storage.getItemRaw('device:' + entry.id)
      if (!(raw?.blob instanceof Blob))
        continue
      const remote = nexoBackgroundFile(entry.id)
      if (!uploaded.has(entry.id)) {
        const reply = await nexoNativeFetch(nexoDesignUrl(remote), {
          method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: raw.blob,
        })
        if (!reply.ok)
          throw new Error(String(reply.status))
        uploaded.add(entry.id)
        localStorage.setItem(nexoUploadedKey, JSON.stringify([...uploaded]))
      }
      const { blob, url, ...meta } = raw
      scenes.push({ id: entry.id, remote, fileType: blob.type, meta })
    }
    const backgroundSettings: Record<string, string> = {}
    for (const name of nexoBackgroundSettings) {
      const value = localStorage.getItem(name + nexoDesignSuffix)
      if (value !== null)
        backgroundSettings[name] = value
    }
    const reply = await nexoNativeFetch(nexoDesignUrl('personaje.json'), {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        version: 1,
        cards: localStorage.getItem(nexoCardsKey) ?? '',
        active: localStorage.getItem(nexoActiveKey) ?? '',
        models,
        backgrounds,
        scenes,
        backgroundSettings,
        preferences: nexoPreferences(),
      }),
    })
    if (!reply.ok)
      throw new Error(String(reply.status))
    if (revision === nexoDesignRev)
      localStorage.removeItem(nexoDirtyKey)
  }
  catch (error) {
    console.error('Nexo design save failed:', error)
    toast.error('No se pudo guardar tu personaje en Nextcloud. Se reintentará.')
    nexoScheduleDesign(30000)
  }
}

function nexoScheduleDesign(delay = 2500) {
  if (nexoLocalWiped())
    return
  nexoDesignRev++
  localStorage.setItem(nexoDirtyKey, '1')
  clearTimeout(nexoDesignTimer)
  nexoDesignTimer = setTimeout(() => {
    nexoDesignQueue = nexoDesignQueue.then(nexoPushDesign)
  }, delay)
}

async function nexoStartDesignSync() {
  if (!nexoTenant || nexoDesignStarted)
    return
  nexoDesignStarted = true
  // Con los fondos cargados, el indice que se sube nunca omite los que ya existen.
  await nexoLayout().loadFromIndexedDb()
  nexoBackgroundKnown = new Set(nexoCustomBackgrounds().map(option => option.id))
  await nexoScenes().initializeStore()
  nexoSceneKnown = new Set(nexoCustomScenes().map(entry => entry.id))
  nexoPreferenceSignature = JSON.stringify(nexoPreferences())
  // Tema, idioma y colores se guardan en localStorage; se revisan cada pocos segundos.
  localStorage.setItem(nexoSentinelKey, '1')
  setInterval(() => {
    if (nexoLocalWiped())
      return
    const signature = JSON.stringify(nexoPreferences())
    if (signature === nexoPreferenceSignature)
      return
    nexoPreferenceSignature = signature
    nexoScheduleDesign()
  }, 3000)
  if (localStorage.getItem(nexoDirtyKey))
    nexoScheduleDesign()
  watch(
    [() => cardStore.cards, () => cardStore.activeCardId, () => displayModelsStore.displayModels.map(model => model.id).join(),
      () => nexoLayout().options.map(option => option.id + ':' + option.blur).join(), () => nexoLayout().selectedId,
      () => nexoCustomScenes().map(entry => entry.id).join()],
    () => nexoScheduleDesign(),
    { deep: true },
  )
  watch(() => nexoCustomScenes().map(entry => entry.id), (ids) => {
    const uploaded = new Set(nexoUploaded())
    for (const id of nexoSceneKnown) {
      if (ids.includes(id))
        continue
      uploaded.delete(id)
      void nexoNativeFetch(nexoDesignUrl(nexoBackgroundFile(id)), { method: 'DELETE' }).catch(() => undefined)
    }
    nexoSceneKnown = new Set(ids)
    localStorage.setItem(nexoUploadedKey, JSON.stringify([...uploaded]))
  })
  watch(() => nexoCustomBackgrounds().map(option => option.id), (ids) => {
    const uploaded = new Set(nexoUploaded())
    for (const id of nexoBackgroundKnown) {
      if (ids.includes(id))
        continue
      uploaded.delete(id)
      void nexoNativeFetch(nexoDesignUrl(nexoBackgroundFile(id)), { method: 'DELETE' }).catch(() => undefined)
    }
    nexoBackgroundKnown = new Set(ids)
    localStorage.setItem(nexoUploadedKey, JSON.stringify([...uploaded]))
  })
  displayModelsStore.onDisplayModelsDeleted((ids: string[]) => {
    const uploaded = new Set(nexoUploaded())
    for (const id of ids) {
      uploaded.delete(id)
      for (const format of ['vrm', 'live2d-zip']) {
        void nexoNativeFetch(nexoDesignUrl(nexoModelFile(id, format)), { method: 'DELETE' }).catch(() => undefined)
      }
    }
    localStorage.setItem(nexoUploadedKey, JSON.stringify([...uploaded]))
  })
}

async function configureNexoStageModel() {`)

// Editor de tarjetas: los modulos (modelos de IA y voz) solo los cambia el administrador de la empresa.
// Los usuarios normales conservan el resto de la tarjeta; al guardar se mantienen los modulos que ya tenia.
replace('packages/stage-pages/src/pages/settings/airi-card/components/CardEditor.vue',
  "  { id: 'modules', label: t('settings.pages.card.modules'), icon: 'i-solar:widget-4-bold-duotone' },\n",
  "  ...(document.querySelector<HTMLMetaElement>('meta[name=\"nexo-admin\"]')?.content === 'true'\n    ? [{ id: 'modules', label: t('settings.pages.card.modules'), icon: 'i-solar:widget-4-bold-duotone' }]\n    : []),\n")

// Modelos propios Oshin (por defecto) y Brenda (opcional), junto a los predefinidos. Los archivos los monta docker-compose.yml en stage/nexo/.
// Menu de ajustes del celular: "Audicion" y "Todos los ajustes" llevan a pantallas que solo abre el
// administrador de la empresa (el guardia de rutas las bloquea), asi que se ocultan al resto.
const mobileDrawer = 'packages/stage-layouts/src/components/Layouts/mobile-settings-drawer.vue'
replace(mobileDrawer, 'const settingsOpen = shallowRef(false)\n', `const settingsOpen = shallowRef(false)
const nexoIsAdmin = document.querySelector<HTMLMetaElement>('meta[name="nexo-admin"]')?.content === 'true'
`)
replace(mobileDrawer, `          <div :class="['mx-4 border-t border-neutral-100 dark:border-neutral-700/50']" />
          <!-- Hearing details live in settings, so the composer keeps only the voice input mode. -->
          <RouterLink
            to="/settings/modules/hearing"`, `          <div v-if="nexoIsAdmin" :class="['mx-4 border-t border-neutral-100 dark:border-neutral-700/50']" />
          <!-- Hearing details live in settings, so the composer keeps only the voice input mode. -->
          <RouterLink
            v-if="nexoIsAdmin"
            to="/settings/modules/hearing"`)
replace(mobileDrawer, `          <RouterLink
            to="/settings"
            :class="[`, `          <RouterLink
            v-if="nexoIsAdmin"
            to="/settings"
            :class="[`)
replace(mobileDrawer, `          </RouterLink>
          <div :class="['mx-4 border-t border-neutral-100 dark:border-neutral-700/50']" />
          <GhostButton
            block size="unset"
            :class="['mobile-tool-row min-h-13 rounded-none px-4 py-3']"
            @click="openPanel('about')"`, `          </RouterLink>
          <div v-if="nexoIsAdmin" :class="['mx-4 border-t border-neutral-100 dark:border-neutral-700/50']" />
          <GhostButton
            block size="unset"
            :class="['mobile-tool-row min-h-13 rounded-none px-4 py-3']"
            @click="openPanel('about')"`)

// Baile del asistente: los modelos VRM y MMD escuchan eventos nexo-dance* (los emite
// stage-dance.js). VRM reproduce .vrma nativo y .vmd con retargeting en vivo a sus
// huesos humanoides normalizados; MMD reproduce .vmd en bucle con velocidad ajustable.
const vrmModel = 'packages/stage-ui-three/src/components/Model/VRMModel.vue'
replace(vrmModel, '  AnimationMixer,\n  Box3,', '  AnimationClip,\n  AnimationMixer,\n  Box3,')
replace(vrmModel, '  MeshStandardMaterial,\n  Raycaster,', '  MeshStandardMaterial,\n  NumberKeyframeTrack,\n  QuaternionKeyframeTrack,\n  Raycaster,')
replace(vrmModel, '  SRGBColorSpace,\n  Vector3,', '  SRGBColorSpace,\n  Vector3,\n  VectorKeyframeTrack,')
replace(vrmModel, 'const vrmAnimationMixer = ref<AnimationMixer>()', `const vrmAnimationMixer = ref<AnimationMixer>()

// Nexo baile: eventos nexo-dance* emitidos por assistant/web/assets/stage-dance.js.
// Reproduce .vrma nativo y .vmd con retargeting en vivo a los huesos humanoides
// normalizados del VRM (VRM 0.x y 1.0). No toca nada mas del modelo.
const nexoDance: {
  mixer?: any
  idle?: any
  vrm?: any
  action?: any
  clips: Map<string, any>
  cleanup?: () => void
} = { clips: new Map() }

let nexoDanceIdleCache: WeakMap<object, any> | undefined

function nexoRememberDanceIdle(mixer: any, idle: any) {
  if (!nexoDanceIdleCache)
    nexoDanceIdleCache = ((window as any).__nexoDanceIdle ??= new WeakMap())
  if (mixer && idle)
    nexoDanceIdleCache.set(mixer, idle)
}

function nexoDanceState(dancing: boolean, error?: string) {
  window.dispatchEvent(new CustomEvent('nexo-dance-state', { detail: { dancing, error } }))
}

function nexoUnregisterDance() {
  if (nexoDance.cleanup) {
    nexoDance.cleanup()
    nexoDance.cleanup = undefined
  }
  if (nexoDance.action) {
    try { nexoDance.action.stop() } catch {}
    nexoDance.action = undefined
  }
  if (nexoDance.idle) {
    try {
      nexoDance.idle.reset()
      nexoDance.idle.setEffectiveWeight(1)
      nexoDance.idle.play()
    } catch {}
  }
  nexoDance.mixer = undefined
  nexoDance.idle = undefined
  nexoDance.vrm = undefined
  nexoDance.clips.clear()
  const bound = window as any
  if (bound.__nexoDanceTarget === 'vrm')
    delete bound.__nexoDanceTarget
}

// --- VMD -> pistas de huesos humanoides normalizados de VRM ---
// Parser VMD binario autocontenido + retargeting en vivo. El enfoque de esqueleto
// estandar MMD, IK de piernas y curvas bezier sigue la idea de MOTION PORT
// (https://github.com/nounsgirl/motion-port, MIT License).

const NEXO_I = [0, 0, 0, 1]
const NEXO_Z = [0, 0, 0]
const nexoAdd = (a, b) => [a[0] + b[0], a[1] + b[1], a[2] + b[2]]
const nexoSub = (a, b) => [a[0] - b[0], a[1] - b[1], a[2] - b[2]]
const nexoMul = (a, s) => [a[0] * s, a[1] * s, a[2] * s]
const nexoDot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const nexoLen = a => Math.hypot(a[0], a[1], a[2])
const nexoUnit = a => nexoMul(a, 1 / (nexoLen(a) || 1))
const nexoClamp = (v, a, b) => Math.max(a, Math.min(b, v))
const nexoNormQ = (q) => {
  const l = Math.hypot(q[0], q[1], q[2], q[3])
  return l < 1e-10 ? NEXO_I.slice() : [q[0] / l, q[1] / l, q[2] / l, q[3] / l]
}
const nexoNegQ = q => [-q[0], -q[1], -q[2], -q[3]]
const nexoInvQ = q => [-q[0], -q[1], -q[2], q[3]]
function nexoQm(a, b) {
  return [
    a[3] * b[0] + a[0] * b[3] + a[1] * b[2] - a[2] * b[1],
    a[3] * b[1] - a[0] * b[2] + a[1] * b[3] + a[2] * b[0],
    a[3] * b[2] + a[0] * b[1] - a[1] * b[0] + a[2] * b[3],
    a[3] * b[3] - a[0] * b[0] - a[1] * b[1] - a[2] * b[2],
  ]
}
function nexoRotate(q, v) {
  const p = nexoQm(nexoQm(q, [v[0], v[1], v[2], 0]), nexoInvQ(q))
  return [p[0], p[1], p[2]]
}
function nexoAxis(a, r) {
  const u = nexoUnit(a)
  return [u[0] * Math.sin(r / 2), u[1] * Math.sin(r / 2), u[2] * Math.sin(r / 2), Math.cos(r / 2)]
}
function nexoCross(a, b) {
  return [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]
}
function nexoBetween(a, b) {
  a = nexoUnit(a)
  b = nexoUnit(b)
  const d = nexoDot(a, b)
  if (d < -0.999999) {
    let c = nexoCross(a, [1, 0, 0])
    if (nexoLen(c) < 0.001)
      c = nexoCross(a, [0, 1, 0])
    return nexoAxis(c, Math.PI)
  }
  return nexoNormQ([nexoCross(a, b)[0], nexoCross(a, b)[1], nexoCross(a, b)[2], 1 + d])
}
function nexoSlerp(a, b, t) {
  let d = a[0] * b[0] + a[1] * b[1] + a[2] * b[2] + a[3] * b[3]
  if (d < 0) {
    b = nexoNegQ(b)
    d = -d
  }
  if (d > 0.9995)
    return nexoNormQ([a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, a[2] + (b[2] - a[2]) * t, a[3] + (b[3] - a[3]) * t])
  const theta = Math.acos(nexoClamp(d, -1, 1))
  const s = Math.sin(theta)
  return [
    (a[0] * Math.sin((1 - t) * theta) + b[0] * Math.sin(t * theta)) / s,
    (a[1] * Math.sin((1 - t) * theta) + b[1] * Math.sin(t * theta)) / s,
    (a[2] * Math.sin((1 - t) * theta) + b[2] * Math.sin(t * theta)) / s,
    (a[3] * Math.sin((1 - t) * theta) + b[3] * Math.sin(t * theta)) / s,
  ]
}
function nexoCanonical(s) {
  return s.normalize('NFKC').replace(/\\s/g, '')
}

function nexoParseVmd(buffer) {
  if (buffer.byteLength > 64 * 1024 * 1024)
    throw new Error('el VMD supera los 64 MB')
  const view = new DataView(buffer)
  let offset = 0
  const need = (n) => {
    if (n < 0 || offset + n > view.byteLength)
      throw new Error('el VMD esta incompleto o tiene datos invalidos')
  }
  const u8 = () => { need(1); return view.getUint8(offset++) }
  const u32 = () => { need(4); const v = view.getUint32(offset, true); offset += 4; return v }
  const f32 = () => { need(4); const v = view.getFloat32(offset, true); offset += 4; if (!Number.isFinite(v)) throw new Error('el VMD contiene numeros invalidos'); return v }
  const bytes = (n) => { need(n); const out = new Uint8Array(view.buffer, view.byteOffset + offset, n).slice(); offset += n; return out }
  const decoder = new TextDecoder('shift-jis')
  const text = (n) => {
    const a = bytes(n)
    let z = -1
    for (let i = 0; i < a.length; i++) {
      if (a[i] === 0) { z = i; break }
    }
    return decoder.decode(z < 0 ? a : a.subarray(0, z))
  }
  const count = (size) => {
    const n = u32()
    if (n > 1000000 || n * size > view.byteLength - offset)
      throw new Error('el VMD tiene un numero de datos invalido')
    return n
  }
  const magic = text(30)
  if (magic !== 'Vocaloid Motion Data 0002' && magic !== 'Vocaloid Motion Data file')
    throw new Error('no es un archivo VMD de MMD')
  text(magic === 'Vocaloid Motion Data 0002' ? 20 : 10)
  const bones = new Map()
  const morphs = new Map()
  const iks = new Map()
  let maxFrame = 0
  const insert = (map, rawName, key) => {
    const name = nexoCanonical(rawName)
    if (!name)
      return
    if (!map.has(name))
      map.set(name, [])
    map.get(name).push(key)
  }
  const boneCount = count(111)
  for (let i = 0; i < boneCount; i++) {
    const name = text(15)
    const frame = u32()
    const p = [f32(), f32(), -f32()]
    const q = nexoNormQ([-f32(), -f32(), f32(), f32()])
    const curve = bytes(64)
    insert(bones, name, { frame, p, q, curve })
    if (frame > maxFrame)
      maxFrame = frame
  }
  const morphCount = count(23)
  for (let i = 0; i < morphCount; i++) {
    const name = text(15)
    const frame = u32()
    const weight = f32()
    insert(morphs, name, { frame, weight })
    if (frame > maxFrame)
      maxFrame = frame
  }
  const skip = (size) => {
    if (offset >= view.byteLength)
      return
    const n = count(size)
    bytes(n * size)
  }
  skip(61)
  skip(28)
  skip(9)
  if (offset < view.byteLength) {
    const n = count(9)
    for (let i = 0; i < n; i++) {
      const frame = u32()
      u8()
      const ikCount = count(21)
      for (let j = 0; j < ikCount; j++)
        insert(iks, text(20), { frame, enabled: u8() !== 0 })
    }
  }
  const organize = (map) => {
    for (const [name, keys] of map) {
      const unique = new Map()
      for (const key of keys)
        unique.set(key.frame, key)
      map.set(name, Array.from(unique.values()).sort((a, b) => a.frame - b.frame))
    }
  }
  organize(bones)
  organize(morphs)
  organize(iks)
  if (!boneCount && !morphCount)
    throw new Error('el VMD no tiene movimiento de personaje')
  if (maxFrame > 30 * 60 * 10)
    throw new Error('el VMD dura mas de 10 minutos')
  return { bones, morphs, iks, maxFrame }
}

function nexoBracket(keys, f) {
  if (f <= keys[0].frame)
    return [keys[0], keys[0], 0]
  let hi = keys.length - 1
  if (f >= keys[hi].frame)
    return [keys[hi], keys[hi], 0]
  let lo = 0
  while (lo + 1 < hi) {
    const mid = (lo + hi) >> 1
    if (keys[mid].frame <= f)
      lo = mid
    else
      hi = mid
  }
  return [keys[lo], keys[hi], (f - keys[lo].frame) / (keys[hi].frame - keys[lo].frame)]
}
function nexoBezier(t, c, k) {
  const x1 = nexoClamp(c[k] / 127, 0, 1)
  const y1 = nexoClamp(c[k + 4] / 127, 0, 1)
  const x2 = nexoClamp(c[k + 8] / 127, 0, 1)
  const y2 = nexoClamp(c[k + 12] / 127, 0, 1)
  if (x1 === y1 && x2 === y2)
    return t
  const cubic = (u, a, b) => 3 * (1 - u) * (1 - u) * u * a + 3 * (1 - u) * u * u * b + u * u * u
  let lo = 0
  let hi = 1
  let u = t
  for (let i = 0; i < 18; i++) {
    if (cubic(u, x1, x2) < t)
      lo = u
    else
      hi = u
    u = (lo + hi) / 2
  }
  return cubic(u, y1, y2)
}
function nexoVmdBoneAt(keys, f) {
  if (!keys || !keys.length)
    return { p: NEXO_Z, q: NEXO_I }
  const [a, b, t] = nexoBracket(keys, f)
  if (a === b)
    return a
  return {
    p: [a.p[0] + (b.p[0] - a.p[0]) * nexoBezier(t, a.curve, 0), a.p[1] + (b.p[1] - a.p[1]) * nexoBezier(t, a.curve, 1), a.p[2] + (b.p[2] - a.p[2]) * nexoBezier(t, a.curve, 2)],
    q: nexoSlerp(a.q, b.q, nexoBezier(t, a.curve, 3)),
  }
}
function nexoVmdMorphAt(keys, f) {
  if (!keys || !keys.length)
    return 0
  const [a, b, t] = nexoBracket(keys, f)
  return nexoClamp(a.weight + (b.weight - a.weight) * t, 0, 1)
}
function nexoIkEnabled(keys, f) {
  if (!keys || !keys.length || f < keys[0].frame)
    return true
  let lo = 0
  let hi = keys.length
  while (lo + 1 < hi) {
    const mid = (lo + hi) >> 1
    if (keys[mid].frame <= f)
      lo = mid
    else
      hi = mid
  }
  return keys[lo].enabled
}

function nexoMakeRig(angleDeg) {
  const src = []
  const bindings = []
  const byName = new Map()
  function source(name, parent, p) {
    const n = src.length
    src.push({ name, parent, p })
    byName.set(name, n)
    return n
  }
  function target(name, parent, s, c) {
    const n = bindings.length
    bindings.push({ name, parent, s, c })
    return n
  }
  const root = source('全ての親', -1, NEXO_Z)
  const center = source('センター', root, [0, 1, 0])
  const groove = source('グルーブ', center, NEXO_Z)
  const waist = source('腰', groove, NEXO_Z)
  const lower = source('下半身', waist, NEXO_Z)
  const upper = source('上半身', waist, [0, 0.12, 0])
  const upper2 = source('上半身2', upper, [0, 0.15, 0])
  const hips = target('hips', -1, lower, NEXO_I)
  const spine = target('spine', hips, upper, NEXO_I)
  const chest = target('chest', spine, upper2, NEXO_I)
  const neckS = source('首', upper2, [0, 0.18, 0])
  const neck = target('neck', chest, neckS, NEXO_I)
  const headS = source('頭', neckS, [0, 0.08, 0])
  target('head', neck, headS, NEXO_I)
  const legs = []
  for (const [jp, en, sign] of [['左', 'left', 1], ['右', 'right', -1]]) {
    const c = nexoAxis([0, 0, 1], -sign * angleDeg * Math.PI / 180)
    const shoulderS = source(jp + '肩', upper2, [sign * 0.07, 0.12, 0])
    const shoulder = target(en + 'Shoulder', chest, shoulderS, NEXO_I)
    const armS = source(jp + '腕', shoulderS, [sign * 0.1, 0, 0])
    const arm = target(en + 'UpperArm', shoulder, armS, c)
    const twistS = source(jp + '腕捩', armS, NEXO_Z)
    const elbowS = source(jp + 'ひじ', twistS, nexoRotate(c, [sign * 0.27, 0, 0]))
    const elbow = target(en + 'LowerArm', arm, elbowS, c)
    const handTwist = source(jp + '手捩', elbowS, NEXO_Z)
    const handS = source(jp + '手首', handTwist, nexoRotate(c, [sign * 0.24, 0, 0]))
    const hand = target(en + 'Hand', elbow, handS, c)
    for (const [finger, label, depth] of [['親指', 'Thumb', 0.035], ['人指', 'Index', 0.023], ['中指', 'Middle', 0], ['薬指', 'Ring', -0.023], ['小指', 'Little', -0.045]]) {
      let ps = handS
      let pt = hand
      const parts = label === 'Thumb' ? ['Metacarpal', 'Proximal', 'Distal'] : ['Proximal', 'Intermediate', 'Distal']
      for (let j = 0; j < 3; j++) {
        const p = j === 0 ? [sign * (label === 'Thumb' ? 0.025 : 0.075), 0, depth] : [sign * 0.03, 0, label === 'Thumb' ? 0.03 : 0]
        const s = source(jp + finger + (label === 'Thumb' ? j : j + 1), ps, nexoRotate(c, p))
        pt = target(en + label + parts[j], pt, s, c)
        ps = s
      }
    }
    const thighS = source(jp + '足', lower, [sign * 0.09, -0.05, 0])
    const thigh = target(en + 'UpperLeg', hips, thighS, NEXO_I)
    const kneeS = source(jp + 'ひざ', thighS, [0, -0.43, 0])
    const knee = target(en + 'LowerLeg', thigh, kneeS, NEXO_I)
    const footS = source(jp + '足首', kneeS, [0, -0.44, 0])
    const foot = target(en + 'Foot', knee, footS, NEXO_I)
    const toeS = source(jp + 'つま先', footS, [0, -0.03, 0.12])
    target(en + 'Toes', foot, toeS, NEXO_I)
    const ikParent = source(jp + '足IK親', root, [sign * 0.09, 0, 0])
    const controller = source(jp + '足IK', ikParent, [0, 0.08, 0])
    legs.push({ jp, thighS, kneeS, footS, controller })
  }
  return { src, bindings, byName, legs, root }
}

function nexoPose(rig, vmd, frame) {
  const scale = 0.08
  const { src, bindings, legs, root } = rig
  const p = []
  const q = []
  const local = []
  for (let i = 0; i < src.length; i++) {
    const b = src[i]
    const s = nexoVmdBoneAt(vmd.bones.get(b.name), frame)
    local[i] = s.q
    const t = nexoAdd(b.p, nexoMul(s.p, scale))
    p[i] = b.parent < 0 ? t : nexoAdd(p[b.parent], nexoRotate(q[b.parent], t))
    q[i] = b.parent < 0 ? s.q : nexoQm(q[b.parent], s.q)
  }
  for (const leg of legs) {
    const { jp, thighS: a, kneeS: b, footS: c, controller } = leg
    if (!nexoIkEnabled(vmd.iks.get(jp + '足IK'), frame))
      continue
    const targetPos = p[controller]
    const delta = nexoSub(targetPos, p[a])
    const raw = nexoLen(delta)
    const dist = nexoClamp(raw, 0.010001, 0.869999)
    const dir = raw > 1e-7 ? nexoUnit(delta) : [0, -1, 0]
    let forward = nexoRotate(q[a], [0, 0, 1])
    let bend = nexoSub(forward, nexoMul(dir, nexoDot(forward, dir)))
    if (nexoLen(bend) < 1e-5) {
      forward = nexoRotate(q[root], [1, 0, 0])
      bend = nexoSub(forward, nexoMul(dir, nexoDot(forward, dir)))
    }
    bend = nexoUnit(bend)
    const along = (0.43 * 0.43 - 0.44 * 0.44 + dist * dist) / (2 * dist)
    const height = Math.sqrt(Math.max(0, 0.43 * 0.43 - along * along))
    const knee = nexoAdd(p[a], nexoAdd(nexoMul(dir, along), nexoMul(bend, height)))
    const ankle = nexoAdd(p[a], nexoMul(dir, dist))
    const old = q[a]
    q[a] = nexoQm(nexoBetween(nexoRotate(old, [0, -1, 0]), nexoSub(knee, p[a])), old)
    q[b] = nexoQm(nexoBetween(nexoRotate(q[a], [0, -1, 0]), nexoSub(ankle, knee)), q[a])
    p[b] = knee
    p[c] = ankle
    q[c] = q[controller]
    for (let j = c + 1; j < src.length; j++) {
      if (src[j].parent === c) {
        p[j] = nexoAdd(p[c], nexoRotate(q[c], src[j].p))
        q[j] = nexoQm(q[c], local[j])
      }
    }
  }
  const world = bindings.map(b => nexoNormQ(nexoQm(q[b.s], b.c)))
  const rotations = bindings.map((b, i) => (b.parent < 0 ? world[i] : nexoNormQ(nexoQm(nexoInvQ(world[b.parent]), world[i]))))
  const hipsPos = p[bindings[0].s]
  return { rotations, hipsPos }
}

const NEXO_EXPR_MORPHS = {
  aa: ['あ'],
  ih: ['い'],
  ou: ['う'],
  ee: ['え'],
  oh: ['お'],
  blink: ['まばたき'],
  blinkLeft: ['ウィンク', 'ウィンク2', 'ウィンク左'],
  blinkRight: ['ウィンク右', 'ウィンク2右'],
  happy: ['笑い', 'にこり'],
  angry: ['怒り'],
  sad: ['悲しい'],
  relaxed: ['なごみ'],
  surprised: ['びっくり'],
}

function nexoClipFromVmd(buffer, vrm) {
  const vmd = nexoParseVmd(buffer)
  const rig = nexoMakeRig(35)
  const humanoid = vrm?.humanoid
  if (!humanoid)
    throw new Error('el modelo no tiene esqueleto humanoide VRM')
  const mapped = []
  const bindings = []
  rig.bindings.forEach((b, index) => {
    const node = humanoid.getNormalizedBoneNode(b.name)
    if (node) {
      mapped.push({ index, node, name: b.name })
      bindings.push({ b, index, node })
    }
  })
  const recognized = rig.src.filter(s => vmd.bones.has(s.name)).length
  if (!recognized)
    throw new Error('el VMD no usa huesos estandar de MMD compatibles')
  const morphMap = []
  const expressionManager = vrm.expressionManager
  if (expressionManager) {
    for (const [expression, aliases] of Object.entries(NEXO_EXPR_MORPHS)) {
      const keys = aliases.map(a => vmd.morphs.get(nexoCanonical(a))).filter(Boolean)
      if (!keys.length)
        continue
      const trackName = expressionManager.getExpressionTrackName(expression)
      if (trackName)
        morphMap.push({ trackName, keys })
    }
  }
  const totalFrames = Math.max(1, Math.ceil(vmd.maxFrame))
  const count = totalFrames + 1
  const duration = totalFrames / 30
  const times = new Float32Array(count)
  const values = mapped.map(() => new Float32Array(count * 4))
  const hipsValues = new Float32Array(count * 3)
  const hipsNode = humanoid.getNormalizedBoneNode('hips')
  const baseHips = hipsNode ? hipsNode.position.clone() : { x: 0, y: 1, z: 0 }
  const hipScale = baseHips.y
  const morphValues = morphMap.map(() => new Float32Array(count))
  const prevQ = mapped.map(() => null)
  const metaVersion = vrm.meta?.metaVersion
  for (let i = 0; i < count; i++) {
    const frame = Math.min(vmd.maxFrame, i)
    times[i] = frame / 30
    const pose = nexoPose(rig, vmd, frame)
    for (let j = 0; j < mapped.length; j++) {
      let q = pose.rotations[mapped[j].index]
      if (metaVersion === '0')
        q = [-q[0], q[1], -q[2], q[3]]
      if (i > 0 && nexoDot(q, prevQ[j]) < 0)
        q = nexoNegQ(q)
      prevQ[j] = q
      values[j].set(q, i * 4)
    }
    const hp = pose.hipsPos
    hipsValues[i * 3] = baseHips.x + hp[0] * hipScale
    hipsValues[i * 3 + 1] = baseHips.y + (hp[1] - 1) * hipScale
    hipsValues[i * 3 + 2] = baseHips.z + hp[2] * hipScale
    for (let j = 0; j < morphMap.length; j++) {
      let w = 0
      for (const keys of morphMap[j].keys)
        w = Math.max(w, nexoVmdMorphAt(keys, frame))
      morphValues[j][i] = w
    }
  }
  if (metaVersion === '0') {
    for (let i = 0; i < count; i++) {
      hipsValues[i * 3] = -hipsValues[i * 3]
      hipsValues[i * 3 + 2] = -hipsValues[i * 3 + 2]
    }
  }
  const tracks = []
  mapped.forEach((m, j) => {
    tracks.push(new QuaternionKeyframeTrack(m.node.name + '.quaternion', times, values[j]))
  })
  if (hipsNode)
    tracks.push(new VectorKeyframeTrack(hipsNode.name + '.position', times, hipsValues))
  morphMap.forEach((m, j) => {
    tracks.push(new NumberKeyframeTrack(m.trackName, times, morphValues[j]))
  })
  if (!tracks.length)
    throw new Error('no se pudo crear ninguna pista para este modelo')
  return new AnimationClip('nexo-vmd', duration, tracks)
}

function nexoRegisterDance(mixer: any, idle: any, vrm: any) {
  nexoUnregisterDance()
  nexoDance.mixer = mixer
  nexoDance.idle = idle
  nexoDance.vrm = vrm
  nexoDance.action = undefined
  nexoDance.clips = new Map()
  if (idle)
    nexoRememberDanceIdle(mixer, idle)

  const onDance = async (event: Event) => {
    const detail = (event as CustomEvent).detail || {}
    const url = String(detail.url || '')
    if (!url || !nexoDance.mixer || !nexoDance.vrm)
      return
    const ownerMixer = nexoDance.mixer
    const ownerVrm = nexoDance.vrm
    const kind = String(detail.kind || (/\\.vmd(\\?|#|$)/i.test(url) ? 'vmd' : 'vrma'))
    try {
      let clip = nexoDance.clips.get(kind + ':' + url)
      if (!clip) {
        if (kind === 'vmd') {
          const response = await fetch(url)
          if (!response.ok)
            throw new Error('no se pudo descargar el VMD')
          const buffer = await response.arrayBuffer()
          clip = nexoClipFromVmd(buffer, ownerVrm)
        }
        else {
          const animation = await loadVRMAnimation(url)
          clip = await clipFromVRMAnimation(ownerVrm, animation)
          if (!clip)
            throw new Error('archivo sin animacion VRM')
          reAnchorRootPositionTrack(clip, ownerVrm)
        }
        if (nexoDance.mixer !== ownerMixer)
          return
        nexoDance.clips.set(kind + ':' + url, clip)
      }
      if (nexoDance.mixer !== ownerMixer)
        return
      const action = ownerMixer.clipAction(clip)
      action.reset()
      action.setLoop(2201, Infinity)
      action.setEffectiveTimeScale(Number(detail.speed) || 1)
      if (nexoDance.action && nexoDance.action !== action)
        nexoDance.action.fadeOut(0.4)
      if (nexoDance.idle)
        nexoDance.idle.fadeOut(0.4)
      action.setEffectiveWeight(1)
      action.fadeIn(0.4)
      action.play()
      nexoDance.action = action
      nexoDanceState(true)
    }
    catch (error) {
      console.warn('Nexo dance failed', error)
      if (nexoDance.mixer === ownerMixer)
        nexoDanceState(false, error instanceof Error ? error.message : 'error')
    }
  }
  const onSpeed = (event: Event) => {
    const speed = Number(((event as CustomEvent).detail || {}).speed)
    if (nexoDance.action && Number.isFinite(speed) && speed > 0)
      nexoDance.action.setEffectiveTimeScale(speed)
  }
  const onStop = () => {
    if (nexoDance.action)
      nexoDance.action.fadeOut(0.4)
    nexoDance.action = undefined
    if (nexoDance.idle) {
      nexoDance.idle.reset()
      nexoDance.idle.setEffectiveWeight(1)
      nexoDance.idle.fadeIn(0.4)
      nexoDance.idle.play()
    }
    nexoDanceState(false)
  }
  window.addEventListener('nexo-dance', onDance)
  window.addEventListener('nexo-dance-speed', onSpeed)
  window.addEventListener('nexo-dance-stop', onStop)
  nexoDance.cleanup = () => {
    window.removeEventListener('nexo-dance', onDance)
    window.removeEventListener('nexo-dance-speed', onSpeed)
    window.removeEventListener('nexo-dance-stop', onStop)
  }
  const bound = window as any
  bound.__nexoDanceTarget = 'vrm'
  bound.__nexoDanceReady = true
  window.dispatchEvent(new CustomEvent('nexo-dance-ready', { detail: { target: 'vrm' } }))
}
`)
replace(vrmModel, '    nextVrmAnimationMixer.clipAction(clip).play()\n', `    const nexoIdleAction = nextVrmAnimationMixer.clipAction(clip)
    nexoIdleAction.play()
    nexoRememberDanceIdle(nextVrmAnimationMixer, nexoIdleAction)
    nexoRegisterDance(nextVrmAnimationMixer, nexoIdleAction, _vrm)
`)
replace(vrmModel, `        commitManagedVrmInstance(reusableInstance, currentLoadReason)
        didCommitLoad = true
`, `        commitManagedVrmInstance(reusableInstance, currentLoadReason)
        didCommitLoad = true
        nexoRegisterDance(reusableInstance.mixer, nexoDanceIdleCache?.get(reusableInstance.mixer), reusableInstance.vrm)
`)
replace(vrmModel, `onUnmounted(() => {
  componentCleanUp('component-unmount')
})`, `onUnmounted(() => {
  nexoUnregisterDance()
  componentCleanUp('component-unmount')
})`)

const mmdAnimationManager = 'packages/stage-ui-mmd/src/composables/mmd/animation-manager.ts'
replace(mmdAnimationManager, '  function setPhysicsEnabled(enabled: boolean): void {', `  /** Adjusts playback speed for every motion (used by the Nexo dance button). */
  function setTimeScale(scale: number): void {
    mixer.timeScale = Number.isFinite(scale) && scale > 0 ? scale : 1
  }

  function setPhysicsEnabled(enabled: boolean): void {`)
replace(mmdAnimationManager, '    setIdleMotion,\n    setPhysicsEnabled,', '    setIdleMotion,\n    setTimeScale,\n    setPhysicsEnabled,')

const mmdScene = 'packages/stage-ui-mmd/src/components/scenes/MMD.vue'
replace(mmdScene, 'const clock = new Clock()\nlet rafHandle = 0', `const clock = new Clock()
let rafHandle = 0

// Nexo baile: eventos nexo-dance* de assistant/web/assets/stage-dance.js.
// Reproduce .vmd nativos en bucle sobre el esqueleto del modelo MMD, con velocidad.
const nexoDance: { cleanup?: () => void, clips: Map<string, any> } = { clips: new Map() }
const NEXO_DANCE_CLIP = 'nexo-dance'

function nexoDanceState(dancing: boolean, error?: string) {
  window.dispatchEvent(new CustomEvent('nexo-dance-state', { detail: { dancing, error } }))
}

function nexoUnregisterDance() {
  if (nexoDance.cleanup) {
    nexoDance.cleanup()
    nexoDance.cleanup = undefined
  }
  nexoDance.clips.clear()
  const bound = window as any
  if (bound.__nexoDanceTarget === 'mmd')
    delete bound.__nexoDanceTarget
}

function nexoRegisterDance() {
  nexoUnregisterDance()
  const onDance = async (event: Event) => {
    const detail = (event as CustomEvent).detail || {}
    const url = String(detail.url || '')
    if (!url || !mesh || !animation)
      return
    const kind = String(detail.kind || (/\\.vmd(\\?|#|$)/i.test(url) ? 'vmd' : ''))
    if (kind !== 'vmd') {
      nexoDanceState(false, 'los bailes .vrma solo funcionan con modelos VRM; para MMD usa un .vmd')
      return
    }
    const ownerMesh = mesh
    const ownerAnimation = animation
    try {
      let clip = nexoDance.clips.get(url)
      if (!clip) {
        clip = await loadMMDAnimationClip(url, ownerMesh)
        if (!clip || clip.tracks.length === 0)
          throw new Error('el VMD no coincide con los huesos o expresiones de este modelo')
        nexoDance.clips.set(url, clip)
      }
      if (mesh !== ownerMesh || animation !== ownerAnimation)
        return
      ownerAnimation.registerClip(NEXO_DANCE_CLIP, clip)
      const speed = Number(detail.speed)
      ownerAnimation.setTimeScale(Number.isFinite(speed) && speed > 0 ? speed : 1)
      if (!ownerAnimation.playAction(NEXO_DANCE_CLIP, { loop: true, crossfade: 0.4 }))
        throw new Error('no se pudo iniciar el baile')
      nexoDanceState(true)
    }
    catch (error) {
      console.warn('Nexo dance failed', error)
      if (mesh === ownerMesh)
        nexoDanceState(false, error instanceof Error && error.message ? error.message : 'no se pudo leer el VMD')
    }
  }
  const onSpeed = (event: Event) => {
    const speed = Number(((event as CustomEvent).detail || {}).speed)
    if (animation && Number.isFinite(speed) && speed > 0)
      animation.setTimeScale(speed)
  }
  const onStop = () => {
    if (!animation)
      return
    animation.setTimeScale(1)
    animation.playIdle(0.4)
    nexoDanceState(false)
  }
  window.addEventListener('nexo-dance', onDance)
  window.addEventListener('nexo-dance-speed', onSpeed)
  window.addEventListener('nexo-dance-stop', onStop)
  nexoDance.cleanup = () => {
    window.removeEventListener('nexo-dance', onDance)
    window.removeEventListener('nexo-dance-speed', onSpeed)
    window.removeEventListener('nexo-dance-stop', onStop)
  }
  const bound = window as any
  bound.__nexoDanceTarget = 'mmd'
  bound.__nexoDanceReady = true
  window.dispatchEvent(new CustomEvent('nexo-dance-ready', { detail: { target: 'mmd' } }))
}
`)
replace(mmdScene, `    // Bind any motions imported before this model mounted.
    await syncMotions()
  }`, `    // Bind any motions imported before this model mounted.
    await syncMotions()
    nexoRegisterDance()
  }`)
replace(mmdScene, `  resolved = undefined
  mmdStore.isModelLoaded = false
}`, `  resolved = undefined
  mmdStore.isModelLoaded = false
  nexoUnregisterDance()
}`)
replace(`${stageUI}/stores/display-models.ts`, 'const displayModelsPresets: DisplayModel[] = [',
  "const displayModelsPresets: DisplayModel[] = [\n  { id: 'preset-vrm-oshin', format: DisplayModelFormat.VRM, type: 'url', url: '/airi/stage/nexo/Oshin.vrm', name: 'Oshin', previewImage: '/airi/stage/nexo/Oshin-preview.png', importedAt: 1733113886841 },\n  { id: 'preset-vrm-brenda', format: DisplayModelFormat.VRM, type: 'url', url: '/airi/stage/nexo/Brenda.vrm', name: 'Brenda', importedAt: 1733113886842 },")
