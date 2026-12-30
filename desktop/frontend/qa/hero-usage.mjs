// Source inventory, not a coverage target. A shared wrapper counts once where
// it actually renders HeroUI. Report intrinsic controls even when intentional.
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseSync, Visitor } from "vite";

const controls = new Set("a button input textarea select label option fieldset form details summary progress meter table dialog menu kbd".split(" "));

export function inventory(source) {
  const root = fileURLToPath(source);
  const components = new Set();
  const views = new Map();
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

    const { program, errors } = parseSync(path, code);
    if (errors.length) throw new SyntaxError(`${file}: ${errors[0].message}`);
    const imports = new Map();
    const view = { components: new Set(), imports: [] };
    views.set(file, view);
    for (const item of program.body) {
      if (item.source?.value?.startsWith(".") && item.importKind !== "type" && item.exportKind !== "type") {
        view.imports.push(join(dirname(file), item.source.value));
      }
      if (item.type !== "ImportDeclaration" || item.source.value !== "@heroui/react") continue;
      for (const spec of item.specifiers) {
        if (spec.type === "ImportNamespaceSpecifier") imports.set(spec.local.name, "*");
        if (spec.type === "ImportSpecifier") imports.set(spec.local.name, spec.imported.name ?? spec.imported.value);
      }
    }
    new Visitor({
      JSXOpeningElement(node) {
        const [tag, part] = code.slice(node.name.start, node.name.end).split(".");
        const imported = imports.get(tag);
        if (imported) view.components.add(imported === "*" ? part : imported);
        if (controls.has(tag)) {
          const line = code.slice(0, node.start).split(/\r\n?|\n/).length;
          report(tag, line, code.slice(node.name.end, node.end));
        }
      },
    }).visit(program);
    for (const component of view.components) components.add(component);
  }

  return {root, components, native, views};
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
  const website = new URL("../../../website/", import.meta.url);
  if (!existsSync(new URL(".vitepress/theme/", website))) {
    console.warn("Website skipped. The optional website submodule is not present.");
  } else {
    for (const folder of [".vitepress/theme/", "docs/"]) {
      const source = new URL(folder, website);
      if (existsSync(source)) printInventory(source);
    }
  }
}
