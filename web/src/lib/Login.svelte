<script>
  // The login form. It is an ordinary form with the usual names, so that a password manager (Bitwarden...) finds it.
  import { api } from './api.js';
  import { t, i18n } from './i18n.svelte.js';
  let { user = false } = $props(); // user: a user name was chosen too
  let name = $state('');
  let password = $state('');
  let msg = $state('');
  let busy = $state(false);

  async function enter(e) {
    e.preventDefault();
    busy = true;
    msg = '';
    // read in the boxes themselves: some password managers fill them without telling the page
    const f = new FormData(e.currentTarget);
    try {
      await api('/api/login', 'POST', { username: f.get('username') || name, password: f.get('password') || password });
      location.reload();
    } catch (err) {
      msg = err.message;
      password = '';
    }
    busy = false;
  }
</script>

<div class="wrap">
  <form method="post" action="/api/login" onsubmit={enter}>
    <img src="/logo.svg" alt="" width="54" height="54" />
    <h1>Audiograft</h1>
    <label class:off={!user}><span>{t('User name')}</span><input name="username" type="text" autocomplete="username" autocapitalize="none" spellcheck="false" bind:value={name} /></label>
    <label><span>{t('Password')}</span><input name="password" type="password" autocomplete="current-password" required bind:value={password} /></label>
    <button class="primary" type="submit" disabled={busy}>{busy ? '…' : t('Log in')}</button>
    <p class="bad" role="alert">{t(msg)}</p>
    <button type="button" class="lang" onclick={() => { i18n.lang = i18n.lang === 'fr' ? 'en' : 'fr'; }}>{i18n.lang === 'fr' ? 'English' : 'Français'}</button>
  </form>
</div>

<style>
  .wrap { min-height: 100dvh; display: grid; place-items: center; padding: 1em; }
  form { width: min(360px, 100%); display: grid; gap: .9em; border: 1px solid var(--c-dl); border-radius: 16px; padding: 1.6em 1.4em 1em; justify-items: center; }
  h1 { margin: 0; font-size: 1.35em; color: var(--gold2); }
  label { width: 100%; display: grid; gap: .3em; }
  label span { font-size: .85em; color: var(--dim); }
  /* still there for the password manager, which wants a name to go with the password */
  .off { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  input { width: 100%; box-sizing: border-box; min-height: 44px; font-size: 16px; }
  .primary { width: 100%; min-height: 44px; }
  .bad { min-height: 1.3em; margin: 0; }
  .lang { background: transparent; border: 0; color: var(--dim); }
</style>
