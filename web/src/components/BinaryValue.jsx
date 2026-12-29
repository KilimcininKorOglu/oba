import { Download } from 'lucide-react';
import { binarySize, isJPEG } from '../utils/attributeValue';

export default function BinaryValue({ name, value }) {
  return (
    <div className="flex items-center gap-4">
      {isJPEG(value) && (
        <img src={`data:image/jpeg;base64,${value.base64}`} alt={name} className="h-24 rounded-lg" />
      )}
      <a
        href={`data:application/octet-stream;base64,${value.base64}`}
        download={isJPEG(value) ? `${name}.jpg` : name}
        className="flex items-center gap-2 text-sm text-blue-500 hover:text-blue-400 font-sans"
      >
        <Download className="w-4 h-4" />
        Download file ({binarySize(value)})
      </a>
    </div>
  );
}
