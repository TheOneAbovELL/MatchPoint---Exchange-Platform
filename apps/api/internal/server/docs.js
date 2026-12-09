// Renders the OpenAPI document without any third-party code.
(async () => {
  const spec = await (await fetch('/api/openapi.json')).json();
  const el = (tag, text, className) => {
    const node = document.createElement(tag);
    if (text !== undefined) node.textContent = text;
    if (className) node.className = className;
    return node;
  };

  const shape = (schema, seen = new Set()) => {
    if (!schema) return null;
    if (schema.$ref) {
      const name = schema.$ref.split('/').pop();
      if (seen.has(name)) return name;
      return shape(spec.components.schemas[name], new Set([...seen, name]));
    }
    if (schema.type === 'array') return [shape(schema.items, seen)];
    if (schema.type === 'object') {
      return Object.fromEntries(Object.entries(schema.properties ?? {}).map(([k, v]) => [k, shape(v, seen)]));
    }
    return schema.enum ? schema.enum.join(' | ') : (schema.format ?? schema.type ?? 'any');
  };
  const block = (title, schema) => {
    const wrap = el('div');
    wrap.append(el('h4', title), el('pre', JSON.stringify(shape(schema), null, 2)));
    return wrap;
  };

  document.getElementById('description').textContent = spec.info.description;
  const root = document.getElementById('operations');
  root.textContent = '';
  let currentTag = '';
  const operations = Object.entries(spec.paths)
    .flatMap(([path, item]) => Object.entries(item).map(([method, op]) => ({ path, method: method.toUpperCase(), op })))
    .sort((a, b) => a.op.tags[0].localeCompare(b.op.tags[0]) || a.path.localeCompare(b.path));

  for (const { path, method, op } of operations) {
    if (op.tags[0] !== currentTag) {
      currentTag = op.tags[0];
      root.append(el('h2', currentTag));
    }
    const details = el('details');
    const summary = el('summary');
    summary.append(el('span', method, `method ${method}`), el('code', path), el('span', ` — ${op.summary}`));
    details.append(summary);
    if (op.description) details.append(el('p', op.description));
    details.append(el('p', op.security ? `Requires a bearer token${op['x-required-role'] ? ' with the admin role' : ''}.` : 'Public.'));
    for (const p of op.parameters ?? []) {
      details.append(el('p', `${p.in} parameter ${p.name}${p.description ? ': ' + p.description : ''}`));
    }
    if (op.requestBody) details.append(block('Request body', op.requestBody.content['application/json'].schema));
    for (const [status, response] of Object.entries(op.responses)) {
      if (status.startsWith('2') && response.content) {
        details.append(block(`Response ${status}`, response.content['application/json'].schema));
      } else {
        details.append(el('p', `${status}: ${response.description}`));
      }
    }
    root.append(details);
  }
})();
