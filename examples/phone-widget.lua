-- Breadbar widget for the phone: link state and battery. Clicking opens or
-- closes the phone panel through the breadpair daemon.
local M = bread.module({ name = "phone-link", version = "1.0.0" })

local state = { connected = false, level = nil, charging = false }

local function build()
    local children = {
        { type = "label", text = "Phone", style = { color = state.connected and "fg" or "dim" } },
    }
    if state.connected and state.level then
        local color = "green"
        if state.level <= 20 then
            color = "red"
        elseif state.level <= 40 then
            color = "yellow"
        end
        local text = tostring(state.level) .. "%" .. (state.charging and "+" or "")
        children[#children + 1] = { type = "label", text = text, style = { color = color, size = "sm" } }
    end
    local tip
    if state.connected and state.level then
        tip = "Phone " .. state.level .. "%" .. (state.charging and ", charging" or "") .. ". Click to open or close."
    elseif state.connected then
        tip = "Phone connected. Click to open or close."
    else
        tip = "Phone not connected. Click to open."
    end
    return {
        visible = true,
        tooltip = tip,
        root = {
            type = "box",
            orientation = "horizontal",
            spacing = 5,
            on_click = "toggle",
            children = children,
        },
    }
end

local function update()
    bread.widget.update("bar", build())
end

function M.on_load()
    bread.widget.register({
        id = "bar",
        placement = "left_of_clock",
        order = 5,
        visible = true,
        tooltip = "Phone",
        root = { type = "label", text = "Phone" },
    })
    update()
    bread.on("bread.phone.connected", function()
        state.connected = true
        update()
    end)
    bread.on("bread.phone.disconnected", function()
        state.connected = false
        state.level = nil
        state.charging = false
        update()
    end)
    bread.on("bread.phone.battery", function(e)
        state.connected = true
        state.level = tonumber(e.data.level)
        state.charging = e.data.charging == true
        update()
    end)
    bread.on("bread.bar.widget_clicked", function(e)
        if e.data and type(e.data.widget_id) == "string" and e.data.widget_id:match("^phone%-link%.") then
            bread.emit("bread.command.phone.toggle", {})
        end
    end)
    bread.emit("bread.command.phone.status", {})
end

return M
