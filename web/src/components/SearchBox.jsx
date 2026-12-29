import { useState, useRef, useEffect } from 'react';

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
    <input
      type="search"
      value={text}
      onChange={handleChange}
      placeholder={placeholder}
      aria-label={placeholder}
      className="w-full max-w-sm mb-4 px-4 py-2 bg-zinc-800 border border-zinc-700 rounded-lg text-zinc-100 placeholder-zinc-500 focus:outline-none focus:border-blue-500"
    />
  );
}
