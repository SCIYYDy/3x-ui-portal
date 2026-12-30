export function applySiteFavicon(logoUrl: string): void {
  if (typeof document === 'undefined') return
  const cleanUrl = (logoUrl || '').trim()
  const targetHref = cleanUrl || '/favicon.ico?v=default'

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
  if (iconLink.getAttribute('href') !== targetHref) {
    iconLink.setAttribute('href', targetHref)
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
