import { Download } from 'lucide-react';
import { binarySize, isJPEG } from '../utils/attributeValue';
import { linkClass } from '../utils/styles';

export default function BinaryValue({ name, value }) {
  return (
    <div className="flex items-center gap-4 font-sans">
      {isJPEG(value) && (
        <img src={`data:image/jpeg;base64,${value.base64}`} alt={name} className="h-24 rounded-lg" />
      )}
      <a
        href={`data:application/octet-stream;base64,${value.base64}`}
        download={isJPEG(value) ? `${name}.jpg` : name}
        className={`inline-flex items-center gap-2 ${linkClass}`}
      >
        <Download className="size-4" aria-hidden="true" />
        Download file ({binarySize(value)})
      </a>
    </div>
  );
}
