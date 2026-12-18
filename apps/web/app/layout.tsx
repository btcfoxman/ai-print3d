import "./style.css";
export const metadata = {
  title: "Print3D · Custom portrait keepsakes",
  description:
    "A personal sculpture made from your favorite photo, with a private memory studio.",
};
export default function Layout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
