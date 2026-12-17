// The URL contains only a page and, when needed, the existing public-facing
// inventory identifier. Authentication and operation state stay on the Manager.
const machineIdPattern = /^[A-Za-z0-9_-]{22}$/
const simpleRoutes = {
  overview: '#/overview',
  machines: '#/machines',
  'maintenance-list': '#/maintenance',
  backups: '#/backups',
  settings: '#/settings',
}

function simple(page) {
  return { page, id: null, returnPage: null }
}

export function parseNavigation(hash) {
  for (const [page, path] of Object.entries(simpleRoutes)) {
    if (hash === path) return simple(page)
  }
  const match = /^#\/(machines|maintenance)\/([A-Za-z0-9_-]{22})(\/detail)?$/.exec(hash)
  if (match) {
    const [, section, id, fromDetail] = match
    if (section === 'machines' && !fromDetail) return { page: 'detail', id, returnPage: null }
    if (section === 'maintenance') return { page: 'maintenance', id,
      returnPage: fromDetail ? 'detail' : 'maintenance-list' }
  }
  return simple('overview')
}

export function navigationHash({ page, id, returnPage }) {
  if (Object.hasOwn(simpleRoutes, page)) return simpleRoutes[page]
  if (page === 'detail' || page === 'maintenance') {
    const section = page === 'detail' ? 'machines' : 'maintenance'
    if (typeof id !== 'string' || !machineIdPattern.test(id)) return `#/${section}`
    const suffix = page === 'maintenance' && returnPage === 'detail' ? '/detail' : ''
    return `#/${section}/${id}${suffix}`
  }
  return simpleRoutes.overview
}

export function resolveNavigation(requested, machines, inventoryKnown) {
  const route = parseNavigation(navigationHash(requested))
  if (!route.id || !inventoryKnown) return route
  const item = machines.find(machine => machine.id === route.id)
  if (!item) return simple(route.page === 'maintenance' ? 'maintenance-list' : 'machines')
  if (route.page === 'maintenance' && item.pendingAgent) return { page: 'detail', id: route.id, returnPage: null }
  return route
}
