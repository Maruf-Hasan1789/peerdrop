// Use the standard arrow-key pattern for tabs and theme radio buttons.
document.querySelectorAll('[role="tablist"], [role="radiogroup"]').forEach(group => {
    const controls = [...group.querySelectorAll('[role="tab"], [role="radio"]')];
    function sync(current) {
        controls.forEach(control => { control.tabIndex = control === current ? 0 : -1; });
    }
    controls.forEach(control => control.addEventListener("click", () => sync(control)));
    group.addEventListener("keydown", event => {
        const index = controls.indexOf(document.activeElement);
        if (index < 0) return;
        let next;
        if (event.key === "ArrowRight" || event.key === "ArrowDown") next = (index + 1) % controls.length;
        if (event.key === "ArrowLeft" || event.key === "ArrowUp") next = (index - 1 + controls.length) % controls.length;
        if (event.key === "Home") next = 0;
        if (event.key === "End") next = controls.length - 1;
        if (next === undefined) return;
        event.preventDefault();
        controls[next].click();
        controls[next].focus();
    });
});
