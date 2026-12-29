export default function EmptyState({ title, description }) {
  return (
    <div className="px-4 py-14">
      <h2 className="text-xl font-semibold">{title}</h2>
      {description && <p className="mt-1 max-w-prose text-muted">{description}</p>}
    </div>
  );
}
