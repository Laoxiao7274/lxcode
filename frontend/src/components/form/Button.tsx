// 表单组件 · Button：黑主 / 描边次 / 危险三档（原生 button 的默认皮肤不进表单）。
import type { ButtonHTMLAttributes } from "react";

export function Button({
  variant = "ghost",
  className,
  type = "button",
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: "primary" | "ghost" | "danger" }) {
  const base = variant === "primary" ? "fd-btn-p" : variant === "danger" ? "fd-btn-d" : "fd-btn-g";
  return (
    <button
      type={type}
      className={base + (className ? " " + className : "")}
      {...rest}
    />
  );
}
