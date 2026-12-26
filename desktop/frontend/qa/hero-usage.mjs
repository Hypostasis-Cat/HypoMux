// Source inventory, not a coverage target. A shared wrapper counts once where
// it actually renders HeroUI. Report intrinsic controls even when intentional.
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const controls = new Set("a button input textarea select label option fieldset form details summary progress meter table dialog menu kbd".split(" "));

export function inventory(source) {
  const root = fileURLToPath(source);
  const components = new Set();
  const native = [];
  const files = readdirSync(root, { recursive: true }).filter(name =>
    /\.(tsx|jsx|vue)$/.test(name) && !/\.(test|spec)\.[jt]sx$/.test(name));
  let parseVue;
  if (files.some(file => file.endsWith(".vue"))) {
    const require = createRequire(source);
    try {
      parseVue = require("vue/compiler-sfc").parse;
    } catch (error) {
      if (error.code !== "MODULE_NOT_FOUND") throw error;
      console.warn("Vue templates skipped. Install the website dependencies to include them.");
    }
  }

  for (const file of files.sort()) {
    const path = join(root, file);
    const code = readFileSync(path, "utf8");
    const report = (tag, line, attributes) => {
      const recipe = attributes.match(/\b(?:nativeLink|\w+Variants)\s*\(/)?.[0].split("(")[0];
      native.push({file, line, tag, recipe});
    };
    if (file.endsWith(".vue")) {
      if (!parseVue) continue;
      const { descriptor, errors } = parseVue(code, { filename: path });
      if (errors.length) throw errors[0];
      function visit(node) {
        if (controls.has(node.tag)) report(node.tag, node.loc.start.line, node.props.map(p => p.loc.source).join(" "));
        node.children?.forEach(visit);
      }
      if (descriptor.template?.ast) visit(descriptor.template.ast);
      continue;
    }

    const doc = ts.createSourceFile(path, code, ts.ScriptTarget.Latest);
    const imports = new Map();
    for (const item of doc.statements) {
      if (!ts.isImportDeclaration(item) || item.moduleSpecifier.text !== "@heroui/react") continue;
      const bindings = item.importClause?.namedBindings;
      if (bindings && ts.isNamespaceImport(bindings)) imports.set(bindings.name.text, "*");
      for (const spec of bindings?.elements ?? []) imports.set(spec.name.text, (spec.propertyName ?? spec.name).text);
    }
    function visit(node) {
      if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
        const [tag, part] = node.tagName.getText(doc).split(".");
        const imported = imports.get(tag);
        if (imported) components.add(imported === "*" ? part : imported);
        if (controls.has(tag)) report(tag, doc.getLineAndCharacterOfPosition(node.getStart(doc)).line + 1, node.attributes.getText(doc));
      }
      ts.forEachChild(node, visit);
    }
    visit(doc);
  }

  return {root, components, native};
}

function printInventory(source) {
  const {root, components, native} = inventory(source);
  console.log(`\n${relative(process.cwd(), root)} · ${components.size} HeroUI React components`);
  console.log([...components].sort().join(", "));
  console.log(`Native controls and links (${native.length}):`);
  for (const {file, line, tag, recipe} of native) {
    console.log(`  ${relative(process.cwd(), join(root, file))}:${line}  <${tag}>${recipe ? "  " + recipe : ""}`);
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  printInventory(new URL("../src/", import.meta.url));
  const website = new URL("../../../website/.vitepress/theme/", import.meta.url);
  if (existsSync(website)) printInventory(website);
  else console.warn("Website skipped. The optional website submodule is not present.");
}
