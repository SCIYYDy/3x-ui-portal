export function applySiteFavicon(logoUrl: string): void {
  if (typeof document === 'undefined') return
  const cleanUrl = (logoUrl || '').trim()

  let iconLink = document.getElementById('portal-favicon') as HTMLLinkElement | null
  if (!iconLink) {
    iconLink = document.querySelector('link[rel="icon"]') as HTMLLinkElement | null
  }
  if (!iconLink) {
    iconLink = document.createElement('link')
    iconLink.rel = 'icon'
    document.head.appendChild(iconLink)
  }
  iconLink.id = 'portal-favicon'

  const currentHref = iconLink.getAttribute('href') || ''
  const targetHref = cleanUrl || (currentHref === '/favicon.ico' ? '/favicon.ico' : '/favicon.ico?v=default')
  if (currentHref !== targetHref) {
    iconLink.setAttribute('href', targetHref)
  }
  if (!cleanUrl && iconLink.hasAttribute('type')) {
    iconLink.removeAttribute('type')
  }

  let appleLink = document.getElementById('portal-apple-touch-icon') as HTMLLinkElement | null
  if (!appleLink) {
    appleLink = document.querySelector('link[rel="apple-touch-icon"]') as HTMLLinkElement | null
  }
  if (cleanUrl) {
    if (!appleLink) {
      appleLink = document.createElement('link')
      appleLink.rel = 'apple-touch-icon'
      document.head.appendChild(appleLink)
    }
    appleLink.id = 'portal-apple-touch-icon'
    if (appleLink.getAttribute('href') !== cleanUrl) {
      appleLink.setAttribute('href', cleanUrl)
    }
  } else if (appleLink) {
    appleLink.remove()
  }
}
