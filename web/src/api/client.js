class ObaAPI {
  constructor(baseURL = '/api/v1') {
    this.baseURL = baseURL;
    this.token = null;
  }

  setToken(token) {
    this.token = token;
  }

  // send is the one way to the server for a signed-in user. After a page reload
  // there is no token in memory, and the cookie alone identifies the user.
  async send(method, path, body = null) {
    const headers = { 'Content-Type': 'application/json' };
    if (this.token) {
      headers['Authorization'] = `Bearer ${this.token}`;
    }

    const response = await fetch(`${this.baseURL}${path}`, {
      method,
      headers,
      credentials: 'include',
      body: body ? JSON.stringify(body) : null
    });

    if (response.status === 401) {
      this.setToken(null);
      window.location.href = '/login';
      throw new Error('Unauthorized');
    }
    return response;
  }

  async request(method, path, body = null) {
    const response = await this.send(method, path, body);

    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      const error = new Error(body.message || 'Request failed');
      error.status = response.status;
      throw error;
    }

    if (response.status === 204) return null;
    return response.json();
  }

  async login(dn, password) {
    const headers = { 'Content-Type': 'application/json' };
    const response = await fetch(`${this.baseURL}/auth/bind`, {
      method: 'POST',
      headers,
      credentials: 'include',
      body: JSON.stringify({ dn, password })
    });

    // A proxy answers with a page when no server is behind it.
    const data = await response.json().catch(() => {
      throw new Error('The server does not answer');
    });

    if (response.ok && data.success && data.token) {
      this.setToken(data.token);
    }

    return data;
  }

  // The cookie holds the session and only the server can remove it, so a failed
  // logout is an error: the user is still signed in.
  async logout() {
    const response = await fetch(`${this.baseURL}/auth/logout`, {
      method: 'POST',
      credentials: 'include',
    });
    if (!response.ok) throw new Error('Logout failed');
    this.setToken(null);
  }

  /**
   * Returns the user of the session cookie, or null without a session. It does not
   * use send, because a signed-out user is a normal answer here.
   */
  async whoAmI() {
    const response = await fetch(`${this.baseURL}/auth/whoami`, { credentials: 'include' });
    if (response.status === 401) return null;
    if (!response.ok) throw new Error('The server does not answer');
    return response.json();
  }

  async getBaseDN() {
    const { baseDN } = await this.request('GET', '/config/public');
    return baseDN;
  }

  getSchema() {
    return this.request('GET', '/schema');
  }

  addSchemaAttribute(attribute) {
    return this.request('POST', '/schema/attributes', attribute);
  }

  deleteSchemaDefinition(oid) {
    return this.request('DELETE', `/schema/${encodeURIComponent(oid)}`);
  }

  getHealth() {
    return this.request('GET', '/health');
  }

  getStats() {
    return this.request('GET', '/stats');
  }

  getActivities(limit = 10) {
    return this.request('GET', `/activities?limit=${limit}`);
  }

  getEntry(dn) {
    return this.request('GET', `/entries/${encodeURIComponent(dn)}`);
  }

  searchEntries(params) {
    const query = new URLSearchParams(params).toString();
    return this.request('GET', `/search?${query}`);
  }

  /**
   * Returns the lowercase names of the attributes without an equality rule, such as
   * jpegPhoto. The server cannot delete a single value of them (RFC 4512, 2.5.1).
   */
  async getAttributesWithoutEquality() {
    const { entries } = await this.searchEntries({
      baseDN: 'cn=subschema',
      scope: 'base',
      filter: '(objectClass=subschema)',
      attributes: 'attributeTypes'
    });
    const definitions = entries[0]?.attributes.attributeTypes ?? [];
    const names = definitions
      .filter(definition => !/ (EQUALITY|SUP) /.test(definition))
      .flatMap(definition => definition.match(/ NAME (\([^)]*\)|'[^']*')/)?.[1].match(/[\w-]+/g) ?? []);
    return new Set(names.map(name => name.toLowerCase()));
  }

  addEntry(dn, attributes) {
    return this.request('POST', '/entries', { dn, attributes });
  }

  modifyEntry(dn, changes) {
    return this.request('PATCH', `/entries/${encodeURIComponent(dn)}`, { changes });
  }

  deleteEntry(dn) {
    return this.request('DELETE', `/entries/${encodeURIComponent(dn)}`);
  }

  moveEntry(dn, newRDN, deleteOldRDN = true, newSuperior = null) {
    return this.request('POST', `/entries/${encodeURIComponent(dn)}/move`, {
      newRDN,
      deleteOldRDN,
      newSuperior
    });
  }

  disableEntry(dn) {
    return this.request('POST', `/entries/${encodeURIComponent(dn)}/disable`);
  }

  enableEntry(dn) {
    return this.request('POST', `/entries/${encodeURIComponent(dn)}/enable`);
  }

  unlockEntry(dn) {
    return this.request('POST', `/entries/${encodeURIComponent(dn)}/unlock`);
  }

  getLockStatuses(dns) {
    return this.request('POST', '/lock-status', { dns });
  }

  compare(dn, attribute, value) {
    return this.request('POST', '/compare', { dn, attribute, value });
  }

  bulk(operations, stopOnError = false) {
    return this.request('POST', '/bulk', { operations, stopOnError });
  }

  getACL() {
    return this.request('GET', '/acl');
  }

  getACLRules() {
    return this.request('GET', '/acl/rules');
  }

  getACLRule(index) {
    return this.request('GET', `/acl/rules/${index}`);
  }

  addACLRule(rule, index = -1) {
    return this.request('POST', '/acl/rules', { rule, index });
  }

  updateACLRule(index, rule) {
    return this.request('PUT', `/acl/rules/${index}`, rule);
  }

  deleteACLRule(index) {
    return this.request('DELETE', `/acl/rules/${index}`);
  }

  setDefaultPolicy(policy) {
    return this.request('PUT', '/acl/default', { policy });
  }

  reloadACL() {
    return this.request('POST', '/acl/reload');
  }

  validateACL(config) {
    return this.request('POST', '/acl/validate', config);
  }

  getConfig() {
    return this.request('GET', '/config');
  }

  getConfigSection(section) {
    return this.request('GET', `/config/${section}`);
  }

  updateConfigSection(section, data) {
    return this.request('PATCH', `/config/${section}`, data);
  }

  reloadConfig() {
    return this.request('POST', '/config/reload');
  }

  validateConfig(config) {
    return this.request('POST', '/config/validate', config);
  }

  async getLogs(params = {}) {
    const query = new URLSearchParams(params).toString();
    const response = await this.send('GET', `/logs?${query}`);

    const answer = await response.json();
    if (answer.error === 'log_store_disabled') {
      return { entries: [], total_count: 0, disabled: true };
    }
    if (!response.ok) {
      throw new Error(answer.message || 'Failed to fetch logs');
    }
    return answer;
  }

  async getLogStats() {
    const response = await this.send('GET', '/logs/stats');
    if (!response.ok) return null;
    return response.json();
  }

  async clearLogs() {
    return this.request('DELETE', '/logs');
  }

  async exportLogs(params = {}) {
    const query = new URLSearchParams(params).toString();
    const response = await this.send('GET', `/logs/export?${query}`);
    if (!response.ok) throw new Error('Export failed');
    return { file: await response.blob(), missing: response.headers.get('X-Missing-Nodes') };
  }

  async streamSearch(params, onEntry) {
    const query = new URLSearchParams(params).toString();
    const response = await this.send('GET', `/search/stream?${query}`);

    if (!response.ok) {
      throw new Error('Stream search failed');
    }

    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';

    while (true) {
      const { done, value } = await reader.read();
      if (done) break;

      buffer += decoder.decode(value, { stream: true });
      const lines = buffer.split('\n');
      buffer = lines.pop();

      for (const line of lines) {
        if (line.trim()) {
          const entry = JSON.parse(line);
          onEntry(entry);
        }
      }
    }
  }

  // Cluster endpoints
  getClusterStatus() {
    return this.request('GET', '/cluster/status');
  }

  getClusterHealth() {
    return this.request('GET', '/cluster/health');
  }

  getClusterLeader() {
    return this.request('GET', '/cluster/leader');
  }
}

export const api = new ObaAPI();
export default api;
