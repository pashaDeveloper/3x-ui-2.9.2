// Check server-rendered pages with the same Vue compiler shipped by the panel.
// This checks syntax/template compilation; it does not replace browser layout QA.
const fs = require('node:fs');
const vm = require('node:vm');
global.document = {
  createElement() {
    return {
      set innerHTML(value) {
        this.textContent = value.replace(/&(?:lt|gt|amp|quot|apos|#39|#10|#9);/g, entity => ({
          '&lt;': '<', '&gt;': '>', '&amp;': '&', '&quot;': '"', '&apos;': "'", '&#39;': "'", '&#10;': '\n', '&#9;': '\t',
        })[entity]);
      },
    };
  },
};
const Vue = require('../web/assets/vue/vue.min.js');
for (const file of process.argv.slice(2)) {
  const html = fs.readFileSync(file, 'utf8');
  const scripts = [...html.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/gi)];
  scripts.forEach((match, index) => new vm.Script(match[1], { filename: `${file}:script-${index}` }));
  const template = html.match(/<a-layout id="app"[\s\S]*?(?=<script)/)?.[0];
  if (!template) throw new Error(`App template missing: ${file}`);
  const warnings = [];
  const compiled = Vue.compile(template, { delimiters: ['[[', ']]'], warn: message => warnings.push(message) });
  if (warnings.length) throw new Error(`${file}: ${warnings.join('\n')}`);
  if (typeof compiled.render !== 'function') throw new Error(`Render compilation failed: ${file}`);
  console.log(`${file}: inline JavaScript and Vue template passed`);
}
