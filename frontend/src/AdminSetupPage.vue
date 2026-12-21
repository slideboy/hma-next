<script setup>
import { onBeforeUnmount, ref } from 'vue'
import { adminLogin, adminSetup, ApiError } from './adminAuth.js'
import { language, languages, setLanguage, t } from './i18n.js'
const emit = defineEmits(['authenticated', 'initialized'])
const username = ref('admin')
const password = ref('')
const confirm = ref('')
const pending = ref(false)
const errorKey = ref('')
let mounted = true
onBeforeUnmount(() => { mounted = false; password.value = ''; confirm.value = '' })
async function submit() {
 if (pending.value) return
 errorKey.value = ''
 const name = username.value.trim()
 if ([...password.value].length < 12) {
  errorKey.value = 'setup.passwordTooShort'; return
 }
 if (!/^[a-zA-Z0-9_.-]{3,64}$/.test(name) || new TextEncoder().encode(password.value).length > 256 || password.value !== confirm.value) {
  errorKey.value = 'setup.invalid'; return
 }
 pending.value = true
 try {
  await adminSetup(name,password.value,confirm.value)
  const session = await adminLogin(name,password.value)
  if (mounted) emit('authenticated', session)
 } catch (error) {
  if (!mounted) return
  if (error instanceof ApiError && error.status === 409) { emit('initialized'); return }
  errorKey.value = error instanceof ApiError && error.status === 403 ? 'auth.invalidOrigin' : 'setup.failed'
 } finally { password.value=''; confirm.value=''; if (mounted) pending.value=false }
}
</script>

<template>
  <main class="setup-page">
    <section class="setup-card" aria-labelledby="setup-title">
      <header><strong>HMA NEXT</strong><div role="group" :aria-label="t('auth.language')"><button v-for="entry in languages" :key="entry.code" type="button" :aria-pressed="language === entry.code" @click="setLanguage(entry.code)">{{ entry.code.toUpperCase() }}</button></div></header>
      <h1 id="setup-title">{{ t('setup.title') }}</h1>
      <p>{{ t('setup.description') }}</p>
      <form @submit.prevent="submit" :aria-busy="pending">
        <label for="setup-username">{{ t('auth.username') }}</label>
        <input id="setup-username" v-model="username" type="text" autocomplete="username" maxlength="64" required :disabled="pending" />
        <label for="setup-password">{{ t('auth.password') }}</label>
        <input id="setup-password" v-model="password" type="password" autocomplete="new-password" required :disabled="pending" aria-describedby="setup-password-help" />
        <p id="setup-password-help" class="password-help"><span aria-hidden="true">ⓘ</span> {{ t('setup.passwordHelp') }}</p>
        <label for="setup-confirm">{{ t('setup.confirm') }}</label>
        <input id="setup-confirm" v-model="confirm" type="password" autocomplete="new-password" required :disabled="pending" />
        <p v-if="errorKey" role="alert" class="error">{{ t(errorKey) }}</p>
        <button type="submit" :disabled="pending">{{ t(pending ? 'setup.creating' : 'setup.submit') }}</button>
      </form>
    </section>
  </main>
</template>
<style scoped>
.setup-page{min-height:100dvh;display:grid;place-items:center;padding:24px;background:#172127;color:#f5f2ee}
.setup-card{width:min(480px,100%);padding:35px;border:1px solid #65777c;border-radius:20px;background:#24353d;box-shadow:0 20px 70px #0006}
header{display:flex;justify-content:space-between;align-items:center;color:#eab180}header button{margin-left:7px;padding:7px;border:1px solid #7e8990;border-radius:6px;background:#283b44;color:white;cursor:pointer}
h1{font:normal 35px Georgia,serif;margin:35px 0 15px}p{line-height:1.55;color:#d0d9d8}
form{display:flex;flex-direction:column;gap:12px;margin-top:24px}label{font-weight:700}input{min-height:48px;padding:12px;border:1px solid #73868c;border-radius:8px;background:#132026;color:white;font:inherit}
form button{margin-top:12px;padding:15px;border:1px solid #f1bd92;border-radius:9px;background:#e4a775;color:#172127;font-weight:800;cursor:pointer}form button:disabled{opacity:.6;cursor:default}.error{color:#ffb6a7}.password-help{margin:0;font-size:1rem;font-weight:700;color:#eab180}

/* G1.4 - Finition des commandes. */
header button[aria-pressed="true"]{background:var(--hma-copper-face);border-color:var(--hma-copper-edge);color:var(--hma-copper-text);box-shadow:var(--hma-copper-shadow)}
form button{background:var(--hma-primary-face);border-color:var(--hma-primary-edge);color:var(--hma-primary-text);box-shadow:var(--hma-primary-shadow)}
header button[aria-pressed="true"]:hover:not(:disabled),form button:hover:not(:disabled){filter:brightness(1.09)}
</style>
