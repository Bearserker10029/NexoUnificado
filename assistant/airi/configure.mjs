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

// Baile del asistente: el modelo VRM escucha eventos nexo-dance* (los emite stage-dance.js) y
// cambia de la animacion de reposo a un baile .vrma en bucle. No toca nada mas del modelo.
const vrmModel = 'packages/stage-ui-three/src/components/Model/VRMModel.vue'
replace(vrmModel, 'const vrmAnimationMixer = ref<AnimationMixer>()', `const vrmAnimationMixer = ref<AnimationMixer>()

const nexoDance: { mixer?: any, idle?: any, vrm?: any, action?: any, clips: Map<string, any> } = { clips: new Map() }

function nexoDanceState(dancing: boolean, error?: string) {
  window.dispatchEvent(new CustomEvent('nexo-dance-state', { detail: { dancing, error } }))
}

function nexoRegisterDance(mixer: any, idle: any, vrm: any) {
  nexoDance.mixer = mixer
  nexoDance.idle = idle
  nexoDance.vrm = vrm
  nexoDance.action = undefined
  nexoDance.clips = new Map()
  const bound = window as any
  if (!bound.__nexoDanceBound) {
    bound.__nexoDanceBound = true
    window.addEventListener('nexo-dance', async (event: Event) => {
      const detail = (event as CustomEvent).detail || {}
      const url = String(detail.url || '')
      if (!url || !nexoDance.mixer || !nexoDance.vrm)
        return
      try {
        let clip = nexoDance.clips.get(url)
        if (!clip) {
          const animation = await loadVRMAnimation(url)
          clip = await clipFromVRMAnimation(nexoDance.vrm, animation)
          if (!clip)
            throw new Error('archivo sin animacion VRM')
          reAnchorRootPositionTrack(clip, nexoDance.vrm)
          nexoDance.clips.set(url, clip)
        }
        const action = nexoDance.mixer.clipAction(clip)
        action.reset()
        action.setLoop(2201, Infinity)
        action.setEffectiveTimeScale(Number(detail.speed) || 1)
        if (nexoDance.action && nexoDance.action !== action)
          nexoDance.action.fadeOut(0.4)
        nexoDance.idle.fadeOut(0.4)
        action.setEffectiveWeight(1)
        action.fadeIn(0.4)
        action.play()
        nexoDance.action = action
        nexoDanceState(true)
      }
      catch (error) {
        console.warn('Nexo dance failed', error)
        nexoDanceState(false, error instanceof Error ? error.message : 'error')
      }
    })
    window.addEventListener('nexo-dance-speed', (event: Event) => {
      const speed = Number(((event as CustomEvent).detail || {}).speed)
      if (nexoDance.action && Number.isFinite(speed) && speed > 0)
        nexoDance.action.setEffectiveTimeScale(speed)
    })
    window.addEventListener('nexo-dance-stop', () => {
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
    })
  }
  bound.__nexoDanceReady = true
  window.dispatchEvent(new CustomEvent('nexo-dance-ready'))
}`)
replace(vrmModel, '    nextVrmAnimationMixer.clipAction(clip).play()\n', `    const nexoIdleAction = nextVrmAnimationMixer.clipAction(clip)
    nexoIdleAction.play()
    nexoRegisterDance(nextVrmAnimationMixer, nexoIdleAction, _vrm)
`)

replace(`${stageUI}/stores/display-models.ts`, 'const displayModelsPresets: DisplayModel[] = [',
  "const displayModelsPresets: DisplayModel[] = [\n  { id: 'preset-vrm-oshin', format: DisplayModelFormat.VRM, type: 'url', url: '/airi/stage/nexo/Oshin.vrm', name: 'Oshin', previewImage: '/airi/stage/nexo/Oshin-preview.png', importedAt: 1733113886841 },\n  { id: 'preset-vrm-brenda', format: DisplayModelFormat.VRM, type: 'url', url: '/airi/stage/nexo/Brenda.vrm', name: 'Brenda', importedAt: 1733113886842 },")
