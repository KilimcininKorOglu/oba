/** The band at the top of a page: its name, a search field and the main actions. */
export default function Header({ title, actions, children }) {
  return (
    <header className="flex shrink-0 flex-wrap items-center gap-x-6 gap-y-3 bg-section px-4 pt-3 pb-4 lg:min-h-28 lg:px-8 lg:py-5">
      <h1 className="min-w-44 truncate text-2xl leading-11 font-bold max-lg:flex-1 max-lg:pl-12 lg:min-w-36 lg:text-[34px] lg:tracking-[-0.01em]">
        {title}
      </h1>
      {children && <div className="min-w-0 flex-1 max-lg:order-last max-lg:basis-full">{children}</div>}
      {actions && <div className={`flex flex-wrap items-center gap-2.5 ${children ? '' : 'lg:ml-auto'}`}>{actions}</div>}
    </header>
  );
}
