import { useState, useRef, useEffect } from 'react';
import { Search } from 'lucide-react';

/** A search field that calls onSearch when the person stops typing. */
export default function SearchBox({ value, onSearch, placeholder }) {
  const [text, setText] = useState(value);
  const [shown, setShown] = useState(value);
  const timer = useRef(null);

  // The URL can change without the field, for example by a link of the menu.
  if (value !== shown) {
    setShown(value);
    if (value !== text.trim()) setText(value);
  }

  useEffect(() => () => clearTimeout(timer.current), []);

  const handleChange = (e) => {
    const typed = e.target.value;
    setText(typed);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => onSearch(typed.trim()), 300);
  };

  return (
    <div className="relative">
      <Search className="pointer-events-none absolute top-3 left-4 size-5 text-muted" aria-hidden="true" />
      <input
        type="search"
        value={text}
        onChange={handleChange}
        placeholder={placeholder}
        aria-label={placeholder}
        className="h-11 w-full rounded-lg bg-white pr-3 pl-12 text-base placeholder:text-muted"
      />
    </div>
  );
}
