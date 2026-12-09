import { computed, onUnmounted, ref } from 'vue'

export interface SpeechPrefs {
  voiceURI?: string
  rate?: number
  pitch?: number
}

const isSupported = typeof window !== 'undefined' && 'speechSynthesis' in window

export function useSpeech() {
  const voices = ref<SpeechSynthesisVoice[]>([])
  const speaking = ref(false)
  const supported = isSupported

  function loadVoices() {
    if (!supported) return
    voices.value = window.speechSynthesis.getVoices()
  }

  if (supported) {
    loadVoices()
    window.speechSynthesis.addEventListener('voiceschanged', loadVoices)
  }

  onUnmounted(() => {
    if (!supported) return
    window.speechSynthesis.removeEventListener('voiceschanged', loadVoices)
    window.speechSynthesis.cancel()
  })

  function resolveVoice(prefs: SpeechPrefs): SpeechSynthesisVoice | null {
    if (!prefs.voiceURI) return null
    return voices.value.find(v => v.voiceURI === prefs.voiceURI) ?? null
  }

  function speak(text: string, prefs: SpeechPrefs = {}): boolean {
    const content = (text || '').trim()
    if (!supported || !content) return false
    window.speechSynthesis.cancel()
    const utter = new SpeechSynthesisUtterance(content)
    const voice = resolveVoice(prefs)
    if (voice) utter.voice = voice
    if (prefs.rate) utter.rate = prefs.rate
    if (prefs.pitch) utter.pitch = prefs.pitch
    utter.onstart = () => { speaking.value = true }
    utter.onend = () => { speaking.value = false }
    utter.onerror = () => { speaking.value = false }
    window.speechSynthesis.speak(utter)
    return true
  }

  function stop() {
    if (!supported) return
    window.speechSynthesis.cancel()
    speaking.value = false
  }

  const voicesByLang = computed(() => {
    const groups = new Map<string, SpeechSynthesisVoice[]>()
    for (const v of voices.value) {
      const lang = v.lang || 'other'
      const list = groups.get(lang) ?? []
      list.push(v)
      groups.set(lang, list)
    }
    return [...groups.entries()].sort((a, b) => a[0].localeCompare(b[0]))
  })

  return { supported, voices, voicesByLang, speaking, speak, stop, resolveVoice }
}
