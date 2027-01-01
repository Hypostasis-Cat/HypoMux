import { Checkbox, Link, Separator, Table } from "@heroui/react";
import { Children, isValidElement, memo, type CSSProperties, type ReactNode } from "react";
import "../theme/table.css";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { useI18n } from "../i18n/i18n";
import { desktopPlatform } from "../platform/desktop";
import { productInfo } from "../product";

// Vite substitutes the entire bilingual document at each reference.
const bundledNotes = __CURRENT_RELEASE_NOTES__;

export function versionNumber(version: string) {
  return version.trim().replace(/^v/i, "");
}

export function installedNotes(version: string, locale: "zh" | "en") {
  if (versionNumber(version) !== productInfo.version) return "";
  return bundledNotes[locale] || bundledNotes.zh || bundledNotes.en;
}

function WebLink({ href, children }: { href?: string; children?: ReactNode }) {
  if (!href || !/^https?:\/\//i.test(href)) return <span>{children}</span>;
  return (
    <Link className="inline-link" href={href} onClick={event => {
      event.preventDefault();
      void desktopPlatform.openURL(href);
    }}>{children}</Link>
  );
}

// GFM inserts whitespace between table nodes. Pass only columns and rows to
// the HeroUI collection, retaining formatted cell contents and alignment.
function elements(children: ReactNode) {
  return Children.toArray(children).filter(isValidElement<{ children?: ReactNode; style?: CSSProperties }>);
}

function NotesTable({ children, label }: { children?: ReactNode; label: string }) {
  const [head, body] = elements(children);
  const columns = elements(elements(head?.props.children)[0]?.props.children);
  if (!columns.length) return null;
  return (
    <Table className="notes-table">
      <Table.ScrollContainer>
        <Table.Content aria-label={label}>
          <Table.Header>
            {columns.map(({ props }, i) =>
              <Table.Column key={i} id={`column-${i}`} isRowHeader={i === 0} style={props.style}>{props.children}</Table.Column>)}
          </Table.Header>
          <Table.Body>
            {elements(body?.props.children).map((row, i) => (
              <Table.Row key={i} id={`row-${i}`}>
                {elements(row.props.children).map(({ props }, j) =>
                  <Table.Cell key={j} style={props.style}>{props.children}</Table.Cell>)}
              </Table.Row>
            ))}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
  );
}

// The dialog already labels the release. Only omit the redundant, exact
// title emitted by our release workflow, preserving all author headings.
function bodyOf(notes: string, version: string) {
  const content = notes.trim();
  const title = /^#{1,2} +v(\S+) +(?:更新日志|release notes)\s*\r?$/im;
  const firstLine = content.split("\n", 1)[0].match(title);
  if (firstLine?.[1] !== versionNumber(version)) return content;
  return content.slice(firstLine[0].length).trimStart();
}

// Download telemetry should not rebuild the Markdown tree or lose a selection.
export const ReleaseNotes = memo(function ReleaseNotes({ notes, version, pageURL }: {
  notes?: string;
  version: string;
  pageURL?: string;
}) {
  const { t, locale } = useI18n();
  const markdown = bodyOf(notes || "", version);
  if (!markdown) {
    return <div className="release-notes-empty">
      <p>{t("about_update_notes_empty")}</p>
      {pageURL && /^https?:\/\//i.test(pageURL) && (
        <WebLink href={pageURL}>{locale === "en" ? "View release page" : "查看发布页面"}</WebLink>
      )}
    </div>;
  }
  return (
    <ReactMarkdown
      remarkPlugins={[remarkGfm]}
      skipHtml
      components={{
        // Reading notes must not load external resources or open local files.
        img: ({ alt }) => <span>{alt || ""}</span>,
        a: ({ href, children }) => <WebLink href={href}>{children}</WebLink>,
        table: ({ children }) => <NotesTable label={t("about_update_notes_label")}>{children}</NotesTable>,
        hr: () => <Separator />,
        input: ({ checked }) => (
          <Checkbox isReadOnly isSelected={!!checked} aria-label={locale === "en" ? "Task status" : "任务状态"}>
            <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
          </Checkbox>
        ),
      }}>
      {markdown}
    </ReactMarkdown>
  );
});
