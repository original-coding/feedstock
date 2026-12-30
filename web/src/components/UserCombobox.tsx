// 可搜索用户选择器：按显示名/用户名/用户 ID 过滤候选；无匹配时回退展示全部候选并可滚动选择。
// 主标签始终为“显示名（@用户名）”；UUID 不默认展示，仅当用户主动按 ID 搜索命中时给出次要提示，并保留 title/data-user-id。
import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { candidateUsers, matchesUserIdOnly, userOptionLabel } from '../lib/userPicker';
import type { User } from '../types';

interface UserComboboxProps {
  users: User[];
  /** 已选用户 ID；空字符串表示未选择。 */
  value: string;
  inputValue: string;
  onInputChange: (text: string) => void;
  onSelect: (user: User) => void;
  disabled?: boolean;
  loading?: boolean;
  id?: string;
  placeholder?: string;
  ariaLabel?: string;
  emptyText?: string;
  inputTestId: string;
  dropdownTestId?: string;
  optionTestId?: string;
  noMatchTestId?: string;
  emptyTestId?: string;
}

export function UserCombobox({
  users,
  value,
  inputValue,
  onInputChange,
  onSelect,
  disabled = false,
  loading = false,
  id,
  placeholder = '输入姓名或用户名搜索（支持粘贴用户 ID）',
  ariaLabel = '搜索要添加的用户',
  emptyText = '暂无可添加用户',
  inputTestId,
  dropdownTestId = 'user-combobox-dropdown',
  optionTestId = 'user-combobox-option',
  noMatchTestId = 'user-combobox-no-match',
  emptyTestId = 'user-combobox-empty',
}: UserComboboxProps) {
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const rootRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const listId = useId();

  const selected = useMemo(() => users.find((u) => u.user_id === value), [users, value]);
  const selectedLabel = selected ? userOptionLabel(selected) : '';
  const isSelectionEcho = value !== '' && inputValue === selectedLabel;
  // 已选用户回显时重新聚焦展示全部候选，方便直接改选；否则按输入内容匹配。
  const result = useMemo(
    () => candidateUsers(users, isSelectionEcho ? '' : inputValue),
    [users, inputValue, isSelectionEcho],
  );
  const displayed = result.users;
  const fallback = result.fallback;
  const showDropdown = open && !disabled && !loading;
  const activeSafe = displayed.length === 0 ? -1 : Math.min(activeIndex, displayed.length - 1);

  useEffect(() => {
    setActiveIndex(0);
  }, [inputValue, users, isSelectionEcho]);

  useEffect(() => {
    if (!open) return;
    const onDocMouseDown = (event: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onDocMouseDown);
    return () => document.removeEventListener('mousedown', onDocMouseDown);
  }, [open]);

  useEffect(() => {
    if (!showDropdown || !listRef.current || activeSafe < 0) return;
    const el = listRef.current.querySelector<HTMLElement>(`[data-index="${activeSafe}"]`);
    el?.scrollIntoView({ block: 'nearest' });
  }, [showDropdown, activeSafe]);

  const choose = (user: User) => {
    onSelect(user);
    setOpen(false);
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (disabled || loading) return;
    switch (event.key) {
      case 'ArrowDown':
        event.preventDefault();
        if (!open) {
          setOpen(true);
          return;
        }
        if (displayed.length > 0) setActiveIndex(Math.min(activeSafe + 1, displayed.length - 1));
        break;
      case 'ArrowUp':
        event.preventDefault();
        if (displayed.length > 0) setActiveIndex(Math.max(activeSafe - 1, 0));
        break;
      case 'Enter':
        if (open && activeSafe >= 0 && displayed[activeSafe]) {
          event.preventDefault();
          choose(displayed[activeSafe]);
        }
        break;
      case 'Escape':
        if (open) {
          event.preventDefault();
          setOpen(false);
        }
        break;
      case 'Tab':
        setOpen(false);
        break;
      default:
        break;
    }
  };

  return (
    <div className="user-combobox" ref={rootRef}>
      <input
        id={id}
        className="input"
        type="text"
        role="combobox"
        aria-label={ariaLabel}
        aria-expanded={showDropdown}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={showDropdown && activeSafe >= 0 ? `${listId}-opt-${activeSafe}` : undefined}
        autoComplete="off"
        placeholder={loading ? '正在加载候选用户…' : placeholder}
        value={inputValue}
        onChange={(e) => {
          onInputChange(e.target.value);
          setOpen(true);
        }}
        onClick={() => {
          if (!disabled && !loading) setOpen(true);
        }}
        onFocus={() => {
          if (!disabled && !loading) setOpen(true);
        }}
        onKeyDown={handleKeyDown}
        disabled={disabled || loading}
        data-testid={inputTestId}
      />
      {showDropdown ? (
        <div className="user-combobox-dropdown" id={listId} role="listbox" ref={listRef} data-testid={dropdownTestId}>
          {users.length === 0 ? (
            <div className="user-combobox-hint" data-testid={emptyTestId}>
              {emptyText}
            </div>
          ) : (
            <>
              {fallback ? (
                <div className="user-combobox-hint" data-testid={noMatchTestId}>
                  未找到匹配「{inputValue.trim()}」的用户，已显示全部候选用户；可继续输入或下滑选择。
                </div>
              ) : null}
              {displayed.map((u, idx) => {
                const isActive = idx === activeSafe;
                const isSelected = u.user_id === value;
                const showIdHint = matchesUserIdOnly(u, inputValue);
                return (
                  <button
                    key={u.user_id}
                    id={`${listId}-opt-${idx}`}
                    type="button"
                    role="option"
                    aria-selected={isSelected}
                    className={`user-combobox-option${isActive ? ' is-active' : ''}${isSelected ? ' is-selected' : ''}`}
                    title={`用户 ID：${u.user_id}`}
                    data-testid={optionTestId}
                    data-user-id={u.user_id}
                    data-index={idx}
                    onMouseDown={(e) => e.preventDefault()}
                    onMouseEnter={() => setActiveIndex(idx)}
                    onClick={() => choose(u)}
                  >
                    <span className="user-combobox-option-name">{userOptionLabel(u)}</span>
                    {showIdHint ? (
                      <span className="user-combobox-option-id mono" data-testid="user-combobox-option-id-hint">
                        按用户 ID 匹配 · {u.user_id}
                      </span>
                    ) : null}
                  </button>
                );
              })}
            </>
          )}
        </div>
      ) : null}
    </div>
  );
}
