import { Hint } from "../../components/ui/Hint";
import { Button, Label, ListBox, Modal, SearchField, Spinner } from "@heroui/react";
import { AppWindow, RefreshCw, SearchX } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { Notice } from "../../components/ui/Notice";
import { useI18n } from "../../i18n/i18n";
import { isDesktopRuntime } from "../../platform/runtime";
import { appServices, type RunningProcess } from "../../platform/services";

type Props = {
  initialValue: string;
  onCancel: () => void;
  onConfirm: (name: string) => void;
};

// This content mounts inside the HeroUI backdrop. Neither a temporary selection
// nor a late list response should escape the dialog that requested it.
export function ProcessPicker({ initialValue, onCancel, onConfirm }: Props) {
  const { locale, t } = useI18n();
  const en = locale === "en";
  const [query, setQuery] = useState("");
  const [selection, setSelection] = useState(initialValue);
  const [processes, setProcesses] = useState<RunningProcess[]>();
  const [failure, setFailure] = useState("");
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    let current = true;
    async function load() {
      try {
        const results = await appServices.routing.listProcessChoices();
        if (current) setProcesses(results ?? []);
      } catch (error) {
        if (!current) return;
        if (import.meta.env.DEV && !isDesktopRuntime()) {
          setProcesses([
            "ApplicationFrameHost.exe", "ChatGPT.exe", "cmd.exe", "codex.exe",
            "conhost.exe", "explorer.exe", "steam.exe", "WindowsTerminal.exe",
          ].map(name => ({ name })));
        } else {
          setFailure(String(error));
        }
      }
    }
    void load();
    return () => { current = false; };
  }, [revision]);

  const matches = useMemo(() => {
    const keyword = query.trim().toLowerCase();
    return processes?.filter(process => !keyword || process.name.toLowerCase().includes(keyword)) ?? [];
  }, [processes, query]);
  const selected = matches.find(process => process.name === selection)?.name;
  const prompt = en ? "Search running processes" : "搜索运行中进程";

  return (
    <Modal.Dialog className="process-dialog">
      <Modal.Header><Modal.Heading>{t("routing_process_dialog_title")}</Modal.Heading></Modal.Header>
      <Modal.Body>
        <SearchField className="hm-search" aria-label={prompt} autoFocus value={query} onChange={setQuery}>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input placeholder={t("routing_process_search_placeholder")} autoComplete="off" spellCheck={false} />
            <SearchField.ClearButton aria-label={en ? "Clear search" : "清空搜索"} />
          </SearchField.Group>
        </SearchField>
        {failure ? (
          <div className="process-message">
            <Notice intent="error">{en ? "Unable to list processes" : "无法读取进程"} · {failure}</Notice>
            <Button size="sm" variant="secondary" onPress={() => { setFailure(""); setRevision(n => n + 1); }}>
              <RefreshCw size={16} />{en ? "Retry" : "重试"}
            </Button>
          </div>
        ) : !processes ? (
          <div className="process-message hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{t("routing_process_loading")}</div>
        ) : matches.length === 0 ? (
          <div className="process-message" role="status">
            <SearchX size={23} aria-hidden="true" />
            {t("routing_process_empty")}
          </div>
        ) : (
          // ListBox.onAction treats a single touch or assistive click as a commit.
          // Keep selection separate and reserve fast confirmation for deliberate gestures.
          <div onDoubleClick={event => {
            if (selected && event.target instanceof Element && event.target.closest('[role="option"][aria-selected="true"]')) onConfirm(selected);
          }} onKeyDownCapture={event => {
            if (event.key !== "Enter" || event.repeat || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
            if (selected && event.target instanceof Element && event.target.matches('[role="option"][aria-selected="true"]')) {
              event.preventDefault();
              event.stopPropagation();
              onConfirm(selected);
            }
          }}>
            <ListBox className="process-list" aria-label={en ? "Running processes" : "运行中进程"}
              items={matches} layout="grid" selectionMode="single" selectionBehavior="replace" disallowEmptySelection
              selectedKeys={selected ? [selected] : []}
              onSelectionChange={keys => setSelection(keys === "all" ? "" : String(keys.values().next().value ?? ""))}>
              {process => (
                <ListBox.Item id={process.name} textValue={process.name}>
                  <span className="process-icon" aria-hidden="true">
                    {process.icon ? <img src={process.icon} alt="" /> : <AppWindow size={17} />}
                  </span>
                  <Hint content={process.name}><Label className="process-name">{process.name}</Label></Hint>
                  <ListBox.ItemIndicator />
                </ListBox.Item>
              )}
            </ListBox>
          </div>
        )}
      </Modal.Body>
      <Modal.Footer>
        <Hint content={selected}>
          <span className="process-selection" role="status">
            {selected ?? (en ? "Select a process to add a rule" : "选择进程后即可添加规则")}
          </span>
        </Hint>
        <Button onPress={onCancel} variant="secondary" size="sm">{t("routing_dialog_cancel")}</Button>
        <Button isDisabled={!selected} onPress={() => selected && onConfirm(selected)} size="sm">
          {en ? "Add process rule" : "添加进程规则"}
        </Button>
      </Modal.Footer>
    </Modal.Dialog>
  );
}
