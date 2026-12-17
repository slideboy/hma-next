import { ref, watch } from 'vue'
import fr from './locales/fr.js'
import en from './locales/en.js'

// Ajouter une langue : créer son dictionnaire, puis l'enregistrer ici.
const dictionaries = { fr, en }
const storageKey = 'hma-next.interface-language'
let savedLanguage = 'fr'
try {
  const value = globalThis.localStorage?.getItem(storageKey)
  if (value && dictionaries[value]) savedLanguage = value
} catch { /* Le choix reste disponible sans stockage local. */ }

export const language = ref(savedLanguage)
export const languages = Object.freeze([
  { code: 'fr', nativeName: 'Français' },
  { code: 'en', nativeName: 'English' },
])

export function setLanguage(code) {
  if (dictionaries[code]) language.value = code
}

export function t(key, variables = {}) {
  const message = dictionaries[language.value]?.[key] ?? dictionaries.fr[key] ?? key
  return String(message).replace(/\{([a-zA-Z0-9_]+)\}/g, (_, variable) =>
    variables[variable] == null ? '{' + variable + '}' : String(variables[variable]))
}

watch(language, (code) => {
  try { globalThis.localStorage?.setItem(storageKey, code) } catch { /* Stockage facultatif. */ }
  if (typeof document !== 'undefined') document.documentElement.lang = code
}, { immediate: true })
