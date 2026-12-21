<script setup>
import { onBeforeUnmount, ref } from 'vue'
import { adminLogin, ApiError } from './adminAuth.js'
import { language, languages, setLanguage, t } from './i18n.js'

const emit = defineEmits(['authenticated'])
const username = ref('')
const password = ref('')
const pending = ref(false)
const errorKey = ref('')
let mounted = true

onBeforeUnmount(() => {
  mounted = false
  password.value = ''
})

function loginError(error) {
  if (!(error instanceof ApiError)) return 'auth.connectionError'
  switch (error.status) {
    case 401: return 'auth.invalidCredentials'
    case 429: return 'auth.rateLimited'
    case 403: return 'auth.invalidOrigin'
    case 404:
    case 405:
    case 503: return 'auth.serviceUnavailable'
    default: return 'auth.connectionError'
  }
}

async function submitLogin() {
  if (pending.value) return
  errorKey.value = ''

  const name = username.value.trim()
  if (!name || !password.value) {
    errorKey.value = 'auth.missingCredentials'
    return
  }
  if (name.length > 64 || new TextEncoder().encode(password.value).length > 256) {
    errorKey.value = 'auth.invalidInput'
    return
  }

  pending.value = true
  try {
    const result = await adminLogin(name, password.value)
    if (!mounted) return
    password.value = ''
    emit('authenticated', result)
  } catch (error) {
    if (mounted) errorKey.value = loginError(error)
  } finally {
    password.value = ''
    if (mounted) pending.value = false
  }
}
</script>

<template>
  <main class="admin-login-page">
    <section class="admin-login-card" aria-labelledby="admin-login-title">
      <div class="admin-login-top">
        <div class="admin-login-brand">
          <span class="admin-login-mark" aria-hidden="true">H</span>
          <div><strong>HMA <em>NEXT</em></strong><small>{{ t('app.tagline') }}</small></div>
        </div>
        <div class="admin-login-languages" :aria-label="t('auth.language')" role="group">
          <button v-for="entry in languages" :key="entry.code" type="button"
            :aria-pressed="language === entry.code" :class="{ active: language === entry.code }"
            :title="entry.nativeName" @click="setLanguage(entry.code)">
            {{ entry.code.toUpperCase() }}
          </button>
        </div>
      </div>

      <div class="admin-login-heading">
        <p class="admin-login-kicker">{{ t('auth.kicker') }}</p>
        <h1 id="admin-login-title">{{ t('auth.title') }}</h1>
        <p>{{ t('auth.description') }}</p>
      </div>

      <form class="admin-login-form" :aria-busy="pending" novalidate @submit.prevent="submitLogin">
        <label for="admin-login-username">{{ t('auth.username') }}</label>
        <input id="admin-login-username" v-model="username" type="text" name="username"
          autocomplete="username" autocapitalize="none" :spellcheck="false"
          maxlength="64" required :disabled="pending" :placeholder="t('auth.usernamePlaceholder')" />

        <label for="admin-login-password">{{ t('auth.password') }}</label>
        <input id="admin-login-password" v-model="password" type="password" name="password"
          autocomplete="current-password" maxlength="256" required :disabled="pending"
          :placeholder="t('auth.passwordPlaceholder')" />

        <p v-if="errorKey" class="admin-login-error" role="alert">{{ t(errorKey) }}</p>
        <button class="admin-login-submit" type="submit" :disabled="pending">
          <span v-if="pending" class="admin-login-spinner" aria-hidden="true"></span>
          {{ t(pending ? 'auth.signingIn' : 'auth.submit') }}
        </button>
      </form>

      <div class="admin-login-footer"><span aria-hidden="true"></span>{{ t('auth.restricted') }}</div>
    </section>
    <p class="admin-login-signature">HMA NEXT</p>
  </main>
</template>

<style scoped>
.admin-login-page{min-height:100vh;min-height:100dvh;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:25px;padding:36px 20px;background:radial-gradient(ellipse at 50% 28%,#3a4950 0%,transparent 56%),repeating-linear-gradient(45deg,transparent 0 44px,#ffffff04 44px 45px),#172127;color:#f3f0ea}
.admin-login-card{position:relative;overflow:hidden;width:100%;max-width:480px;padding:39px 39px 31px;border:1px solid #65777c;border-radius:20px;background:linear-gradient(145deg,#2b3c43,#1b292f 76%);box-shadow:0 25px 70px #050c10a8,inset 0 1px 0 #d2dddd30}
.admin-login-card::before{content:"";position:absolute;top:0;left:0;right:0;height:3px;background:linear-gradient(90deg,#eaa875,transparent)}
.admin-login-top{display:flex;justify-content:space-between;align-items:flex-start;gap:16px}
.admin-login-brand{display:flex;align-items:center;gap:12px;min-width:0}.admin-login-mark{width:49px;height:49px;flex:0 0 49px;display:grid;place-items:center;border:1px solid #b78a67;border-radius:11px;background:#1b292f;color:#ecac77;font-size:29px;font-weight:800}
.admin-login-brand strong{display:block;font-size:22px;line-height:1.1;font-weight:800;font-style:italic;white-space:nowrap}.admin-login-brand em{color:#e5a46f}.admin-login-brand small{display:block;margin-top:5px;color:#c3d0d0;font-size:10px}
.admin-login-languages{display:flex;gap:5px}.admin-login-languages button{padding:6px 8px;border:1px solid #627277;border-radius:7px;background:#223239;color:#c3d0d0;font-size:11px;font-weight:800}.admin-login-languages button.active{color:#f3c399;border-color:#c8966e;background:#3d4240}
.admin-login-heading{margin:50px 0 29px}.admin-login-kicker{margin-bottom:13px;color:#e8ac7d;font-size:11px;font-weight:800;letter-spacing:.16em;text-transform:uppercase}.admin-login-heading h1{font-family:Georgia,"Times New Roman",serif;font-size:43px;line-height:1.1;color:#fff8f0}.admin-login-heading>p:last-child{margin-top:16px;color:#c9d1d2;font-size:15px;line-height:1.65}
.admin-login-form{display:flex;flex-direction:column;gap:10px}.admin-login-form label{margin-top:8px;color:#f0ede7;font-size:14px;font-weight:700}.admin-login-form input{width:100%;min-height:49px;padding:11px 14px;border:1px solid #6a7c81;border-radius:9px;background:#132026;color:#f5f2ee;font:inherit;font-size:16px;outline:none}.admin-login-form input::placeholder{color:#aebec0}.admin-login-form input:focus-visible{border-color:#eba975;box-shadow:0 0 0 3px #dea26f27}.admin-login-form input:disabled{opacity:.6}
.admin-login-error{margin-top:6px;padding:12px;border:1px solid #b87769;border-radius:8px;background:#472f2b;color:#ffddd4;font-size:14px;line-height:1.5}
.admin-login-submit{display:flex;align-items:center;justify-content:center;gap:10px;min-height:52px;margin-top:16px;padding:12px;border:1px solid #ffc99a;border-radius:10px;background:linear-gradient(180deg,#efb67f,#d69258);color:#172329;font:inherit;font-weight:800}.admin-login-submit:hover:not(:disabled){filter:brightness(1.07)}
.admin-login-spinner{width:16px;height:16px;border:2px solid #19303744;border-top-color:#193037;border-radius:50%;animation:admin-spin .7s linear infinite}
.admin-login-footer{display:flex;align-items:center;gap:9px;margin-top:31px;padding-top:22px;border-top:1px solid #58686d;color:#b6c6c6;font-size:12px;line-height:1.5}.admin-login-footer span{width:7px;height:7px;flex:0 0 7px;background:#91d7ab;border-radius:50%}.admin-login-signature{color:#9fadb0;font-size:11px;font-weight:800;letter-spacing:.18em}
@keyframes admin-spin{to{transform:rotate(360deg)}}
@media(max-width:520px){.admin-login-card{padding:31px 24px 27px}.admin-login-heading{margin:42px 0 27px}.admin-login-brand strong{font-size:19px}.admin-login-brand small{font-size:9px}}
@media(prefers-reduced-motion:reduce){.admin-login-spinner{animation:none}}

/* G1.4 - Finition des commandes. */
.admin-login-languages button.active{background:var(--hma-copper-face);border-color:var(--hma-copper-edge);color:var(--hma-copper-text);box-shadow:var(--hma-copper-shadow)}
.admin-login-submit{background:var(--hma-primary-face);border-color:var(--hma-primary-edge);color:var(--hma-primary-text);box-shadow:var(--hma-primary-shadow)}
.admin-login-languages button.active:hover:not(:disabled){filter:brightness(1.09)}
</style>
